package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// loginForm fetches /login and returns the login cookie and CSRF token.
func loginForm(t *testing.T, h http.Handler, query string) (*http.Cookie, string) {
	t.Helper()
	rec := getAs(t, h, "/login"+query, nil)
	c := cookieNamed(rec, loginCookie)
	if rec.Code != 200 || c == nil {
		t.Fatal(rec.Code, c)
	}
	return c, csrfOf(t, rec.Body.String())
}

func TestLoginSuccessSetsStrictHttpOnlyCookie(t *testing.T) {
	p, _, pw := newTestPortal(t)
	h := p.handler()
	c, tok := loginForm(t, h, "")
	form := url.Values{"username": {"lged-pe1"}, "password": {pw["lged/pe1"]}}
	rec := postForm(t, h, "/login", c, tok, form)
	if rec.Code != 303 || rec.Header().Get("Location") != "/inbox" {
		t.Fatal(rec.Code, rec.Body)
	}
	sc := cookieNamed(rec, sessionCookie)
	if sc == nil || !sc.HttpOnly || sc.SameSite != http.SameSiteStrictMode || sc.Secure || sc.Path != "/" || sc.Value == "" {
		t.Fatalf("cookie %+v", sc)
	}
	if r := getAs(t, h, "/inbox", &http.Cookie{Name: sessionCookie, Value: sc.Value}); r.Code != 200 {
		t.Fatal("session not usable", r.Code)
	}
	// through the tunnel: HTTPS is signalled by a loopback peer
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()+"&csrf="+tok))
	req.Host, req.RemoteAddr = "example.com", "127.0.0.1:9"
	req.Header.Set("Origin", "http://example.com")
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(c)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if sc := cookieNamed(rec, sessionCookie); sc == nil || !sc.Secure {
		t.Fatalf("Secure missing behind the tunnel: %+v", sc)
	}
}

func TestLoginWrongPasswordShowsErrorSummary(t *testing.T) {
	p, _, _ := newTestPortal(t)
	h := p.handler()
	c, tok := loginForm(t, h, "")
	rec := postForm(t, h, "/login", c, tok, url.Values{"username": {"lged-pe1"}, "password": {"hunter2-secret"}})
	b := rec.Body.String()
	if rec.Code != 401 || !strings.Contains(b, `id="error-summary"`) || !strings.Contains(b, "Username or password is incorrect") || strings.Contains(b, "hunter2-secret") {
		t.Fatal(rec.Code, b)
	}
	if cookieNamed(rec, sessionCookie) != nil {
		t.Fatal("session issued on failure")
	}
}

func TestLoginRequiresLoginCSRFAndOrigin(t *testing.T) {
	p, _, pw := newTestPortal(t)
	h := p.handler()
	c, tok := loginForm(t, h, "")
	form := func() url.Values { return url.Values{"username": {"lged-pe1"}, "password": {pw["lged/pe1"]}} }
	if r := postForm(t, h, "/login", nil, tok, form()); r.Code != 403 {
		t.Fatal("no login cookie", r.Code)
	}
	if r := postForm(t, h, "/login", c, "wrong", form()); r.Code != 403 {
		t.Fatal("wrong token", r.Code)
	}
	if r := postForm(t, h, "/login", c, "", form()); r.Code != 403 {
		t.Fatal("no token", r.Code)
	}
	form2 := form()
	form2.Set("csrf", tok)
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form2.Encode()))
	req.Host = "example.com"
	req.Header.Set("Origin", "http://evil.example")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatal("cross-origin", rec.Code)
	}
}

func TestLockedAccountMessageHasNoUsernameOracle(t *testing.T) {
	p, _, pw := newTestPortal(t)
	h := p.handler()
	try := func(user, pass, ip string) *httptest.ResponseRecorder {
		c, tok := loginForm(t, h, "")
		req := httptest.NewRequest("POST", "/login", strings.NewReader(url.Values{"username": {user}, "password": {pass}, "csrf": {tok}}.Encode()))
		req.Host, req.RemoteAddr = "example.com", "127.0.0.1:1"
		req.Header.Set("Cf-Connecting-Ip", ip)
		req.Header.Set("Origin", "http://example.com")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(c)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	for i := range 5 {
		try("lged-pe1", "bad", "203.0.113."+string(rune('1'+i)))
	}
	locked := try("lged-pe1", pw["lged/pe1"], "203.0.113.50")
	unknown := try("nobody", "bad", "203.0.113.51")
	for name, r := range map[string]*httptest.ResponseRecorder{"locked": locked, "unknown": unknown} {
		if r.Code != 401 || strings.Contains(r.Body.String(), "Too many") || strings.Contains(strings.ToLower(r.Body.String()), "locked") {
			t.Fatalf("%s: %d %s", name, r.Code, r.Body)
		}
	}
	// one client address spraying accounts is told, and only that client
	for range 20 {
		try("nobody", "bad", "198.51.100.7")
	}
	if r := try("lged-eng1", pw["lged/eng1"], "198.51.100.7"); r.Code != 429 || !strings.Contains(r.Body.String(), "Too many attempts") {
		t.Fatal(r.Code, r.Body)
	}
	// the tunnel address is shared by everyone, so a different Cf-Connecting-Ip is unaffected (Review Focus 5)
	if r := try("lged-eng1", pw["lged/eng1"], "198.51.100.8"); r.Code != 303 {
		t.Fatal(r.Code)
	}
}

func TestLogoutInvalidatesServerSide(t *testing.T) {
	p, _, _ := newTestPortal(t)
	h := p.handler()
	c := p.login(t, "lged/pe1")
	csrf := csrfOf(t, getAs(t, h, "/inbox", c).Body.String())
	rec := postForm(t, h, "/logout", c, csrf, nil)
	if rec.Code != 303 || rec.Header().Get("Location") != "/login" {
		t.Fatal(rec.Code)
	}
	if r := getAs(t, h, "/inbox", c); r.Code != 303 || !strings.HasPrefix(r.Header().Get("Location"), "/login") {
		t.Fatal("old cookie still works", r.Code)
	}
}

func TestLogoutNeedsCSRF(t *testing.T) {
	p, _, _ := newTestPortal(t)
	h := p.handler()
	c := p.login(t, "lged/pe1")
	if r := postForm(t, h, "/logout", c, "", nil); r.Code != 403 {
		t.Fatal(r.Code)
	}
	if r := postForm(t, h, "/logout", c, "forged", nil); r.Code != 403 {
		t.Fatal(r.Code)
	}
	if r := getAs(t, h, "/inbox", c); r.Code != 200 {
		t.Fatal("session must survive a refused logout", r.Code)
	}
}

func TestResetPasswordsDropsSessions(t *testing.T) {
	p, _, _ := newTestPortal(t)
	c := p.login(t, "lged/pe1")
	dir := p.st.root
	if err := run([]string{"accounts", "reset-passwords", "--state", dir, "--sheet", dir + "/../sheet.txt"}); err != nil {
		t.Fatal(err)
	}
	p2, err := newPortal(p.st, p.api, p.now)
	if err != nil {
		t.Fatal(err)
	}
	if r := getAs(t, p2.handler(), "/inbox", c); r.Code != 303 {
		t.Fatal("session survived reset-passwords", r.Code)
	}
}

func TestNextParamIsLocalOnly(t *testing.T) {
	p, _, pw := newTestPortal(t)
	h := p.handler()
	for next, want := range map[string]string{"//evil.example": "/inbox", "https://evil": "/inbox", "/\\evil": "/inbox", "/\t/evil.example": "/inbox", "/\n/evil.example": "/inbox", "/a\x7fb": "/inbox", "": "/inbox", "/tender/T1": "/tender/T1"} {
		c, tok := loginForm(t, h, "")
		rec := postForm(t, h, "/login", c, tok, url.Values{"username": {"lged-pe1"}, "password": {pw["lged/pe1"]}, "next": {next}})
		if rec.Code != 303 || rec.Header().Get("Location") != want {
			t.Errorf("next=%q -> %d %s", next, rec.Code, rec.Header().Get("Location"))
		}
	}
	rec := getAs(t, h, "/login?next=%2F%2Fevil.example", nil)
	if strings.Contains(rec.Body.String(), "evil") {
		t.Fatal("hostile next echoed into the form")
	}
}

func TestLoginPageRedirectsWhenSignedIn(t *testing.T) {
	p, _, _ := newTestPortal(t)
	if r := getAs(t, p.handler(), "/login", p.login(t, "lged/pe1")); r.Code != 303 {
		t.Fatal(r.Code)
	}
}

func TestPasswordResetEndsLiveSessions(t *testing.T) {
	p, _, _ := newTestPortal(t)
	h := p.handler() // the same running store before and after the reset
	c, other := p.login(t, "lged/pe1"), p.login(t, "lged/tec1")
	if r := getAs(t, h, "/inbox", c); r.Code != 200 {
		t.Fatal(r.Code)
	}
	if err := run([]string{"accounts", "reset-passwords", "--state", p.st.root, "--sheet", p.st.root + "/../sheet.txt"}); err != nil {
		t.Fatal(err)
	}
	for _, ck := range []*http.Cookie{c, other} {
		if r := getAs(t, h, "/inbox", ck); r.Code != 303 || !strings.HasPrefix(r.Header().Get("Location"), "/login") {
			t.Fatalf("session survived the reset: %d", r.Code)
		}
	}
	// a session opened after the reset works
	if r := getAs(t, h, "/inbox", p.login(t, "lged/pe1")); r.Code != 200 {
		t.Fatal(r.Code)
	}
}
