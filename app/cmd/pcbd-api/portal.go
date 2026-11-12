package main

import (
	"crypto/subtle"
	"errors"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

type user struct {
	entry  rosterEntry
	sessID string
	sess   *webSession
	down   atomic.Bool // set when a read failed because the ledger is unreachable (not refused)
}

// Methods used by templates (html/template cannot read unexported fields).
func (u *user) Org() string      { return u.entry.Org }
func (u *user) Title() string    { return u.entry.Title }
func (u *user) Username() string { return username(u.entry.Identity) }
func (u *user) CSRF() string     { return u.sess.CSRF }

// portal is the server-rendered client portal; fields for later tasks stay nil until they are wired.
type portal struct {
	st     *stateDir
	accts  *accountStore
	sess   *sessionStore
	gw     gateway
	ipfs   store
	api    *api
	ts     timescale
	health healthProbe
	bank   bankAPI
	sleep  func(time.Duration)
	cfg    portalConfig
	now    func() time.Time
	tmpl   *template.Template
}

// portalConfig carries the oracle settings later tasks use (bank approvals).
type portalConfig struct{ BankURL, BankCA, OracleCert, OracleKey string }

func isNotExist(err error) bool { return errors.Is(err, os.ErrNotExist) }

func newPortal(st *stateDir, a *api, now func() time.Time) (*portal, error) {
	ss, err := newSessionStore(st, now)
	if err != nil {
		return nil, err
	}
	t, err := loadTemplates()
	if err != nil {
		return nil, err
	}
	return &portal{st: st, accts: newAccountStore(st, now), sess: ss, api: a, now: now, tmpl: t, sleep: time.Sleep}, nil
}

func (p *portal) register(m *http.ServeMux) {
	m.HandleFunc("GET /login", p.loginPage)
	m.HandleFunc("POST /login", p.loginSubmit)
	m.HandleFunc("POST /logout", p.auth(p.logout))
	m.HandleFunc("GET /inbox", p.auth(p.inboxPage))
	m.HandleFunc("GET /done", p.auth(p.donePage))
	for _, pat := range []string{"/act/{name}", "/act/{name}/{id}", "/act/{name}/{id}/{sub}"} {
		m.HandleFunc("GET "+pat, p.auth(p.actionGet))
		m.HandleFunc("POST "+pat, p.auth(p.actionPost))
	}
	m.HandleFunc("GET /tenders/{id}", p.auth(p.tenderPage))
	m.HandleFunc("GET /tenders/{id}/audit", p.auditPage)
	m.HandleFunc("GET /system", p.systemPage)
	m.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(staticFS())))
}

// localPath returns next only if it is a same-site absolute path (no scheme, host, backslash or control character).
func localPath(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsRune(next, '\\') {
		return "/inbox"
	}
	for i := 0; i < len(next); i++ {
		if next[i] < 0x20 || next[i] == 0x7f { // browsers strip tabs and newlines, turning "/<TAB>/host" into "//host"
			return "/inbox"
		}
	}
	return next
}

// auth requires a live session; otherwise it redirects to the login page (remembering a GET path).
func (p *portal) auth(h func(http.ResponseWriter, *http.Request, *user)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		u, ok := p.userOf(r)
		if !ok {
			to := "/login"
			if r.Method == http.MethodGet && r.URL.Path != "/login" {
				to += "?next=" + url.QueryEscape(r.URL.RequestURI())
			}
			http.Redirect(w, r, to, http.StatusSeeOther)
			return
		}
		h(w, r, u)
	}
}

// userOf resolves the session cookie to a signed-in user; an unknown account or a password reset since login ends the session.
func (p *portal) userOf(r *http.Request) (*user, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil, false
	}
	s, ok := p.sess.get(c.Value)
	if !ok {
		return nil, false
	}
	e, known := rosterByUser(s.Username)
	if known && (s.Stamp == "" || s.Stamp != p.accts.stamp(s.Username)) {
		p.sess.destroy(c.Value)
		known = false
	}
	if !known {
		return nil, false
	}
	return &user{entry: e, sessID: c.Value, sess: s}, true
}

// optUser is the signed-in user on a public page, or nil.
func (p *portal) optUser(r *http.Request) *user {
	u, _ := p.userOf(r)
	return u
}

// checkCSRF accepts a POST only with the session's token in form field "csrf" and a same-origin Origin/Referer.
func (p *portal) checkCSRF(r *http.Request, u *user) bool {
	got := r.PostFormValue("csrf")
	return subtle.ConstantTimeCompare([]byte(got), []byte(u.sess.CSRF)) == 1 && sameOrigin(r)
}

func (p *portal) loginPage(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if _, ok := p.sess.get(c.Value); ok {
			http.Redirect(w, r, "/inbox", http.StatusSeeOther)
			return
		}
	}
	p.renderLogin(w, r, http.StatusOK, "", "", r.URL.Query().Get("next"))
}

func (p *portal) renderLogin(w http.ResponseWriter, r *http.Request, code int, msg, username, next string) {
	tok, err := randomToken()
	if err != nil {
		http.Error(w, "service temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	setCookie(w, r, loginCookie, tok, 600)
	pg := page{Title: "Sign in", CSRF: tok, Data: loginData{Username: username, Next: localPath(next)}}
	if msg != "" {
		pg.Errors = []fieldError{{"username", msg}}
	}
	p.render(w, r, code, "login", pg)
}

type loginData struct{ Username, Next string }

func (p *portal) loginSubmit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	c, err := r.Cookie(loginCookie)
	if err != nil || !sameOrigin(r) || subtle.ConstantTimeCompare([]byte(c.Value), []byte(r.PostFormValue("csrf"))) != 1 || c.Value == "" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	client := clientAddr(r)
	uname, next := strings.TrimSpace(r.PostFormValue("username")), r.PostFormValue("next")
	a, err := p.accts.authenticate(uname, r.PostFormValue("password"), client)
	var le *lockedError
	switch {
	case errors.As(err, &le) && le.Client:
		log.Printf("login failed for %s (client locked)", client)
		p.renderLogin(w, r, http.StatusTooManyRequests, "Too many attempts. Try again in "+le.Until.Sub(p.now()).Round(time.Minute).String()+".", "", next)
		return
	case err != nil && (errors.Is(err, errBadLogin) || errors.As(err, &le)): // a locked account looks like a wrong password
		log.Printf("login failed for %s", client)
		p.renderLogin(w, r, http.StatusUnauthorized, "Username or password is incorrect", uname, next)
		return
	case err != nil:
		log.Printf("login error for %s: %v", client, err)
		http.Error(w, "service temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	id, _, err := p.sess.create(a.Username, p.accts.stamp(a.Username))
	if err != nil {
		log.Printf("session create: %v", err)
		http.Error(w, "service temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	setCookie(w, r, sessionCookie, id, int(absTimeout.Seconds()))
	setCookie(w, r, loginCookie, "", -1)
	// #nosec G710 -- localPath only returns a same-origin absolute path ("/x", never "//" or "\\")
	http.Redirect(w, r, localPath(next), http.StatusSeeOther)
}

func (p *portal) logout(w http.ResponseWriter, r *http.Request, u *user) {
	if !p.checkCSRF(r, u) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	p.sess.destroy(u.sessID)
	setCookie(w, r, sessionCookie, "", -1)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
