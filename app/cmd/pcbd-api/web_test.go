package main

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLoginPagePassesA11yCheck(t *testing.T) {
	p, _, _ := newTestPortal(t)
	rec := getAs(t, p.handler(), "/login", nil)
	checkPage(t, rec.Body.String())
	b := rec.Body.String()
	for _, want := range []string{`class="skip"`, "ProcureChain-BD — demonstration system", `<main id="main">`, "custodial gateway"} {
		if !strings.Contains(b, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestSignedInPagesPassA11yCheck(t *testing.T) {
	p, _, _ := newTestPortal(t)
	rec := httptest.NewRecorder()
	u := &user{entry: rosterEntry{Identity: "lged/pe1", Org: "LGED", Title: "Procuring entity officer"}, sess: &webSession{CSRF: "tok"}}
	p.render(rec, httptest.NewRequest("GET", "/", nil), 200, "done", page{Title: "Done", User: u, Data: &confirmation{Action: "Published", TenderID: "T1", Signer: "lged/pe1", Txs: []txRef{{"PublishTender", strings.Repeat("a", 64), 9}}}})
	checkPage(t, rec.Body.String())
	for _, want := range []string{strings.Repeat("a", 64), "lged/pe1", "Audit trail"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("done page lacks %q", want)
		}
	}
	rec = httptest.NewRecorder()
	p.render(rec, httptest.NewRequest("GET", "/", nil), 503, "error", page{Title: "Service temporarily unavailable", User: u, Data: "Try again."})
	checkPage(t, rec.Body.String())
	if rec.Code != 503 {
		t.Fatal(rec.Code)
	}
}

func TestLayoutShowsWhoIsSignedIn(t *testing.T) {
	p, _, _ := newTestPortal(t)
	rec := getAs(t, p.handler(), "/inbox", p.login(t, "lged/pe1"))
	checkPage(t, rec.Body.String())
	b := rec.Body.String()
	i := strings.Index(b, `id="who"`)
	if i < 0 {
		t.Fatal(b)
	}
	who := b[i : i+strings.Index(b[i:], "</p>")]
	for _, want := range []string{"LGED", "Procuring entity officer", "lged-pe1"} {
		if !strings.Contains(who, want) {
			t.Errorf("who = %q lacks %q", who, want)
		}
	}
}

func TestErrorSummaryLinksToFields(t *testing.T) {
	p, _, _ := newTestPortal(t)
	if _, err := p.tmpl.New("t-price").Parse(`{{define "t-price"}}{{template "head" .}}{{template "textfield" (field .Errors "price" "Price" "x" "text")}}{{template "foot" .}}{{end}}`); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	p.render(rec, httptest.NewRequest("GET", "/", nil), 400, "t-price", page{Title: "Bid", Errors: []fieldError{{"price", "Enter a whole number"}}})
	b := rec.Body.String()
	for _, want := range []string{`href="#f-price"`, `id="f-price"`, `aria-describedby="e-price"`, `id="e-price"`, `role="alert"`} {
		if !strings.Contains(b, want) {
			t.Errorf("missing %q in %s", want, b)
		}
	}
	checkPage(t, b)
}

func TestTitleIsEscaped(t *testing.T) {
	p, _, _ := newTestPortal(t)
	rec := httptest.NewRecorder()
	p.render(rec, httptest.NewRequest("GET", "/", nil), 200, "error", page{Title: "<script>x</script>", Data: `"><img src=x onerror=alert(1)>`, Notice: "<b>n</b>"})
	b := rec.Body.String()
	if !strings.Contains(b, "&lt;script&gt;") || strings.Contains(b, "<script>x") || strings.Contains(b, "<img src=x") || strings.Contains(b, "<b>n") {
		t.Fatal(b)
	}
}

func TestRenderTemplateErrorIsCleanFailure(t *testing.T) {
	p, _, _ := newTestPortal(t)
	rec := httptest.NewRecorder()
	p.render(rec, httptest.NewRequest("GET", "/", nil), 200, "nope", page{})
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "nope") {
		t.Fatal(rec.Code, rec.Body)
	}
}

func TestStaticCSSServedWithCSP(t *testing.T) {
	p, _, _ := newTestPortal(t)
	for path, ct := range map[string]string{"/static/portal.css": "text/css", "/static/portal.js": "text/javascript"} {
		rec := getAs(t, p.handler(), path, nil)
		if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), ct) {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Header().Get("Content-Type"))
		}
		if rec.Header().Get("Content-Security-Policy") != "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'" || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("headers", rec.Header())
		}
	}
	if rec := getAs(t, p.handler(), "/static/../templates/login.html", nil); rec.Code == 200 {
		t.Fatal("templates must not be served")
	}
}

func TestPortalJSIsSmallAndInlineFree(t *testing.T) {
	b, err := staticFS().Open("portal.js")
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1<<16)
	n, _ := b.Read(buf)
	if lines := strings.Count(string(buf[:n]), "\n"); lines > 60 {
		t.Fatalf("portal.js has %d lines", lines)
	}
}

func TestCheckPageCatchesViolations(t *testing.T) {
	for name, body := range map[string]string{
		"style attr":   `<html lang="en"><body><h1>x</h1><p style="x">a</p></body></html>`,
		"inline style": `<html lang="en"><head><style>a{}</style></head><body><h1>x</h1></body></html>`,
		"inline js":    `<html lang="en"><body><h1>x</h1><script>1</script></body></html>`,
		"handler":      `<html lang="en"><body><h1>x</h1><a onclick="x()">a</a></body></html>`,
		"no lang":      `<html><body><h1>x</h1></body></html>`,
		"two h1":       `<html lang="en"><body><h1>x</h1><h1>y</h1></body></html>`,
		"skipped":      `<html lang="en"><body><h1>x</h1><h3>y</h3></body></html>`,
		"no label":     `<html lang="en"><body><h1>x</h1><input id="a"></body></html>`,
		"no csrf":      `<html lang="en"><body><h1>x</h1><form method="post" action="/x"></form></body></html>`,
		"no alt":       `<html lang="en"><body><h1>x</h1><img src="a"></body></html>`,
		"summary":      `<html lang="en"><body><h1>x</h1><div id="error-summary"></div></body></html>`,
	} {
		if len(pageProblems(body)) == 0 {
			t.Errorf("%s not caught", name)
		}
	}
	ok := `<html lang="en"><body><h1>x</h1><h2>y</h2><label for="a">a</label><input id="a"><form method="post" action="/x"><input type="hidden" name="csrf" value="1"></form></body></html>`
	if p := pageProblems(ok); len(p) != 0 {
		t.Fatal(p)
	}
}

func TestWhenAndCountdown(t *testing.T) {
	if got := when(time.Date(2026, 1, 2, 9, 4, 5, 0, time.UTC).Unix()); got != "2 Jan 2026 15:04:05" {
		t.Fatal(got)
	}
	for d, want := range map[time.Duration]string{-time.Second: "now", 45 * time.Second: "in 45 s", 130 * time.Second: "in 2 min 10 s", 65 * time.Minute: "in 1 h 5 min"} {
		if got := countdownText(d); got != want {
			t.Errorf("%v: %q", d, got)
		}
	}
	h := string(countdown(time.Now().Add(time.Hour).Unix()))
	if !strings.Contains(h, "data-countdown") || !strings.Contains(h, `datetime="`) {
		t.Fatal(h)
	}
}
