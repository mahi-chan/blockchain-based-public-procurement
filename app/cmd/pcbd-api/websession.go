package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

const (
	sessionCookie = "pcbd_session"
	loginCookie   = "pcbd_login"
	idleTimeout   = 30 * time.Minute
	absTimeout    = 8 * time.Hour
	persistEvery  = time.Minute
	sessionsFile  = "sessions.json"
)

// confirmation is what the done page shows once after a successful transaction (kept in the session across the redirect).
type confirmation struct {
	Title    string
	Message  string
	TxID     string
	Block    uint64
	Identity string
	Next     string // where "Continue" leads
}

type webSession struct {
	Username          string
	Created, LastSeen int64
	CSRF              string
	Stamp             string // fingerprint of the account password hash; a password reset changes it and ends the session
	Flash             *confirmation
}

// sessionStore keeps server-side sessions keyed by sha256(cookie value), so a leaked sessions.json cannot be replayed.
type sessionStore struct {
	st  *stateDir
	now func() time.Time

	mu        sync.Mutex
	m         map[string]webSession
	lastSaved time.Time
}

func newSessionStore(st *stateDir, now func() time.Time) (*sessionStore, error) {
	s := &sessionStore{st: st, now: now, m: map[string]webSession{}, lastSaved: now()}
	if err := st.readJSON(sessionsFile, &s.m); err != nil && !isNotExist(err) {
		return nil, err
	}
	return s, nil
}

func sessKey(id string) string { h := sha256.Sum256([]byte(id)); return hex.EncodeToString(h[:]) }

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *sessionStore) persist() error {
	s.lastSaved = s.now()
	return s.st.writeJSON(sessionsFile, s.m)
}

func (s *sessionStore) expired(w webSession, now time.Time) bool {
	return now.Sub(time.Unix(w.LastSeen, 0)) > idleTimeout || now.Sub(time.Unix(w.Created, 0)) > absTimeout
}

// create starts a session for username and returns the cookie value (always a fresh ID: no session fixation).
func (s *sessionStore) create(username, stamp string) (string, *webSession, error) {
	id, err := randomToken()
	if err != nil {
		return "", nil, err
	}
	csrf, err := randomToken()
	if err != nil {
		return "", nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for k, w := range s.m {
		if s.expired(w, now) {
			delete(s.m, k)
		}
	}
	w := webSession{Username: username, Created: now.Unix(), LastSeen: now.Unix(), CSRF: csrf, Stamp: stamp}
	s.m[sessKey(id)] = w
	if err := s.persist(); err != nil {
		delete(s.m, sessKey(id))
		return "", nil, err
	}
	return id, &w, nil
}

// get returns a copy of the live session; call save to store changes to it.
func (s *sessionStore) get(id string) (*webSession, bool) {
	if id == "" {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k, now := sessKey(id), s.now()
	w, ok := s.m[k]
	if !ok {
		return nil, false
	}
	if s.expired(w, now) {
		delete(s.m, k)
		_ = s.persist()
		return nil, false
	}
	w.LastSeen = now.Unix()
	s.m[k] = w
	if now.Sub(s.lastSaved) >= persistEvery {
		_ = s.persist() // best effort: a lost LastSeen only shortens the idle window by under a minute
	}
	return &w, true
}

func (s *sessionStore) save(id string, w *webSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := sessKey(id)
	if _, ok := s.m[k]; !ok {
		return nil // destroyed meanwhile
	}
	s.m[k] = *w
	return s.persist()
}

func (s *sessionStore) destroy(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, sessKey(id))
	_ = s.persist()
}

func (s *sessionStore) destroyUser(username string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, w := range s.m {
		if w.Username == username {
			delete(s.m, k)
		}
	}
	_ = s.persist()
}

func isLoopbackPeer(r *http.Request) bool {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// clientAddr is the address login rate limiting keys on. Behind the Cloudflare tunnel every TCP peer is 127.0.0.1,
// so Cf-Connecting-Ip is believed only from a loopback peer (anyone else could forge it).
func clientAddr(r *http.Request) string {
	if isLoopbackPeer(r) {
		if ip := net.ParseIP(r.Header.Get("Cf-Connecting-Ip")); ip != nil {
			return ip.String()
		}
	}
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

// isHTTPS reports whether the browser used TLS, directly or through the tunnel (X-Forwarded-Proto from a loopback peer only).
func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || (r.Header.Get("X-Forwarded-Proto") == "https" && isLoopbackPeer(r))
}

// sameOrigin checks Origin (else Referer) against the Host header; a request with neither is refused.
func sameOrigin(r *http.Request) bool {
	src := r.Header.Get("Origin")
	if src == "" {
		src = r.Header.Get("Referer")
	}
	u, err := url.Parse(src)
	return src != "" && err == nil && u.Host != "" && u.Host == r.Host
}

func setCookie(w http.ResponseWriter, r *http.Request, name, value string, maxAge int) {
	// #nosec G124 -- Secure is isHTTPS(r): forced on for TLS and tunnelled requests; the loopback http dev/e2e portal cannot carry Secure cookies
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: isHTTPS(r)})
}
