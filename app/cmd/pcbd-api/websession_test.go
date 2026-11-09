package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestClientAddrTrustsCFHeaderOnlyFromLoopback(t *testing.T) {
	for _, c := range []struct{ peer, hdr, want string }{
		{"127.0.0.1:5", "203.0.113.9", "203.0.113.9"},
		{"[::1]:5", "203.0.113.9", "203.0.113.9"},
		{"192.0.2.1:5", "203.0.113.9", "192.0.2.1"},
		{"127.0.0.1:5", "garbage", "127.0.0.1"},
		{"127.0.0.1:5", "", "127.0.0.1"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.peer
		if c.hdr != "" {
			r.Header.Set("Cf-Connecting-Ip", c.hdr)
		}
		if got := clientAddr(r); got != c.want {
			t.Errorf("%+v: got %s", c, got)
		}
	}
}

func TestIsHTTPSAndSameOrigin(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "192.0.2.1:5"
	r.Header.Set("X-Forwarded-Proto", "https")
	if isHTTPS(r) {
		t.Fatal("X-Forwarded-Proto from a non-loopback peer must be ignored")
	}
	r.RemoteAddr = "127.0.0.1:5"
	if !isHTTPS(r) {
		t.Fatal("tunnel https")
	}
	r.Host = "example.com"
	if sameOrigin(r) {
		t.Fatal("no Origin and no Referer must fail")
	}
	r.Header.Set("Referer", "http://example.com/login")
	if !sameOrigin(r) {
		t.Fatal("referer fallback")
	}
	r.Header.Set("Origin", "http://evil.example")
	if sameOrigin(r) {
		t.Fatal("cross origin")
	}
	r.Header.Set("Origin", "null")
	if sameOrigin(r) {
		t.Fatal("null origin")
	}
}

func TestSessionIdleAndAbsoluteTimeout(t *testing.T) {
	p, _, _ := newTestPortal(t)
	clk := p.now
	_ = clk
	h := p.handler()
	c := p.login(t, "lged/pe1")
	adv := func(d time.Duration) {
		now := p.now()
		p.sess.now = func() time.Time { return now.Add(d) }
		p.now = p.sess.now
	}
	adv(29 * time.Minute)
	if r := getAs(t, h, "/inbox", c); r.Code != 200 {
		t.Fatalf("29m idle: %d", r.Code)
	}
	adv(31 * time.Minute) // 31 minutes after the last use
	r := getAs(t, h, "/inbox", c)
	if r.Code != 303 || r.Header().Get("Location") != "/login?next=%2Finbox" {
		t.Fatalf("idle timeout: %d %s", r.Code, r.Header().Get("Location"))
	}
	// kept alive every 20 minutes, the absolute limit still applies
	c = p.login(t, "lged/pe1")
	base := p.now()
	for m := 20; m < 8*60; m += 20 {
		now := base.Add(time.Duration(m) * time.Minute)
		p.sess.now = func() time.Time { return now }
		if r := getAs(t, h, "/inbox", c); r.Code != 200 {
			t.Fatalf("at %dm: %d", m, r.Code)
		}
	}
	end := base.Add(8*time.Hour + time.Minute)
	p.sess.now = func() time.Time { return end }
	if r := getAs(t, h, "/inbox", c); r.Code != 303 {
		t.Fatalf("absolute timeout: %d", r.Code)
	}
}

func TestSessionSurvivesRestart(t *testing.T) {
	p, _, _ := newTestPortal(t)
	c := p.login(t, "lged/pe1")
	p2, err := newPortal(p.st, p.api, p.now)
	if err != nil {
		t.Fatal(err)
	}
	if r := getAs(t, p2.handler(), "/inbox", c); r.Code != 200 {
		t.Fatalf("restart: %d", r.Code)
	}
}

func TestSessionStoreStoresOnlyHashedIDs(t *testing.T) {
	p, _, _ := newTestPortal(t)
	c := p.login(t, "lged/pe1")
	for k := range p.sess.m {
		if k == c.Value {
			t.Fatal("session ID stored in the clear")
		}
	}
	if _, ok := p.sess.get("nonsense"); ok {
		t.Fatal("unknown ID accepted")
	}
	p.sess.destroyUser("lged-pe1")
	if _, ok := p.sess.get(c.Value); ok {
		t.Fatal("destroyUser")
	}
}

func TestAuthRedirectsWithoutCookie(t *testing.T) {
	p, _, _ := newTestPortal(t)
	r := getAs(t, p.handler(), "/inbox", &http.Cookie{Name: sessionCookie, Value: "bogus"})
	if r.Code != 303 || r.Header().Get("Location") != "/login?next=%2Finbox" {
		t.Fatal(r.Code, r.Header())
	}
	if r := postForm(t, p.handler(), "/logout", nil, "x", nil); r.Header().Get("Location") != "/login" {
		t.Fatal(r.Header())
	}
}

func TestSessionSavePersistsFlash(t *testing.T) {
	p, _, _ := newTestPortal(t)
	c := p.login(t, "lged/pe1")
	s, _ := p.sess.get(c.Value)
	s.Flash = &confirmation{Action: "Published", Txs: []txRef{{TxID: "abc"}}}
	if err := p.sess.save(c.Value, s); err != nil {
		t.Fatal(err)
	}
	p2, err := newPortal(p.st, p.api, p.now)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := p2.sess.get(c.Value); !ok || got.Flash == nil || got.Flash.Txs[0].TxID != "abc" {
		t.Fatal(got, ok)
	}
	p.sess.destroy(c.Value)
	if err := p.sess.save(c.Value, s); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.sess.get(c.Value); ok {
		t.Fatal("save must not resurrect a destroyed session")
	}
}

func TestCorruptStateFilesFailClosed(t *testing.T) {
	st := newState(t)
	for _, f := range []string{sessionsFile, accountsFile} {
		if err := os.WriteFile(filepath.Join(st.root, f), []byte("not json"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := newSessionStore(st, time.Now); err == nil {
		t.Fatal("corrupt sessions.json accepted")
	}
	if _, err := newAccountStore(st, time.Now).authenticate("lged-pe1", "x", "c"); err == nil || errors.Is(err, errBadLogin) {
		t.Fatalf("corrupt accounts.json must be an error, not a bad login: %v", err)
	}
	if (&lockedError{Until: time.Unix(0, 0)}).Error() == "" || envOr("PCBD_NO_SUCH_ENV_VAR", "d") != "d" {
		t.Fatal()
	}
}
