package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"pcbd/internal/fabric"
)

func TestPoolRefusesIdentityOutsideRoster(t *testing.T) {
	p := newPool(fabric.Config{NetworkDir: t.TempDir()})
	defer p.Close()
	for _, id := range []string{"lged/Admin", "bppa/evil", "lged/toc2", "", "../x"} {
		if _, err := p.Submit(id, "Fn"); err == nil || !strings.Contains(err.Error(), "identity not served by this portal") {
			t.Errorf("Submit(%q): %v", id, err)
		}
		if _, err := p.Evaluate(id, "Fn"); !errors.Is(err, errNotServed) {
			t.Errorf("Evaluate(%q): %v", id, err)
		}
		if _, err := p.Attribute(id, "bidderId"); !errors.Is(err, errNotServed) {
			t.Errorf("Attribute(%q): %v", id, err)
		}
	}
	for _, org := range []string{"bb", "finance", "nope", ""} { // client-only or unknown orgs have no admin session
		if _, err := p.Admin(org); !errors.Is(err, errNotServed) {
			t.Errorf("Admin(%q): %v", org, err)
		}
	}
	if _, err := p.Admin("lged"); err == nil || errors.Is(err, errNotServed) { // a peer org passes and then fails on missing MSP material
		t.Errorf("Admin(lged): %v", err)
	}
	if _, err := p.Attribute("lged/pe1", "x"); err == nil || errors.Is(err, errNotServed) {
		t.Errorf("Attribute: %v", err)
	}
	// a roster identity passes the roster check and then fails on the missing MSP material, not on the roster
	if _, err := p.Submit("lged/pe1", "Fn"); err == nil || errors.Is(err, errNotServed) {
		t.Errorf("roster identity: %v", err)
	}
}

type errLedger struct{ err error }

func (l errLedger) Evaluate(string, ...string) ([]byte, error) { return nil, l.err }

func health(t *testing.T, err error) (int, string) {
	t.Helper()
	a := &api{led: errLedger{err}, idx: map[string]*entry{}}
	rec := httptest.NewRecorder()
	a.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

func TestHealthzOKWhenChaincodeAnswersNotFound(t *testing.T) {
	if c, b := health(t, status.Error(codes.Unknown, "tender __healthz__ not found")); c != 200 || b != `{"status":"ok","ledger":"ok"}` {
		t.Fatal(c, b)
	}
	if c, _ := health(t, nil); c != 200 {
		t.Fatal(c)
	}
	if c, _ := health(t, status.Error(codes.Aborted, "evaluate failed")); c != 200 {
		t.Fatal("any chaincode answer proves the ledger path", c)
	}
}

func TestHealthzDegradedWhenGatewayDown(t *testing.T) {
	for _, err := range []error{status.Error(codes.Unavailable, "dial tcp 10.0.0.1:7051: connection refused"), errors.New("boom")} {
		c, b := health(t, err)
		if c != 503 || b != `{"status":"degraded","ledger":"unavailable"}` || strings.Contains(b, "10.0.0.1") {
			t.Fatal(c, b)
		}
	}
}

func TestPortalDisabledWithoutStateDir(t *testing.T) {
	a := newH(&fakeLedger{data: map[string]string{
		"GetTender|T1": `{"tenderID":"T1","title":"a","status":"OPENED","peMSP":"LGED","closingAt":5}`,
		"GetTender|T2": `{"tenderID":"T2","title":"b","status":"OPENED","peMSP":"LGED","closingAt":5}`,
		"ListFlags|T1": `[]`, "ListFlags|T2": `[]`,
	}})
	if err := attachPortal(a, "/nonexistent/state", nil, nil, timescale{}, portalConfig{}); err != nil || a.web != nil {
		t.Fatal(err, a.web)
	}
	if rec := get(a, "/login"); rec.Code != 404 {
		t.Fatalf("/login: %d", rec.Code)
	}
	if rec := get(a, "/api/tenders"); rec.Code != 200 {
		t.Fatalf("/api/tenders: %d", rec.Code)
	}
}

func TestPortalEnabledWithStateDirAndRefusesLooseOne(t *testing.T) {
	st := newState(t)
	a := newH(&fakeLedger{})
	if err := attachPortal(a, st.root, newFakeGW(), nil, timescales["showcase"], portalConfig{}); err != nil || a.web == nil {
		t.Fatal(err)
	}
	if rec := get(a, "/login"); rec.Code != http.StatusOK {
		t.Fatalf("/login: %d", rec.Code)
	}
	loose := t.TempDir() // 0700 from TempDir? force a wrong mode
	if err := chmod(loose, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := attachPortal(newH(&fakeLedger{}), loose, nil, nil, timescale{}, portalConfig{}); err == nil || !strings.Contains(err.Error(), "chmod 700") {
		t.Fatalf("a loose state dir must abort: %v", err)
	}
}

func TestTimescalesMirrorChaincode(t *testing.T) {
	want := map[string]timescale{"showcase": {20, 5, 600}, "demo": {5, 2, 180}, "real": {86400, 900, 259200}}
	if len(timescales) != 3 {
		t.Fatal(timescales)
	}
	for k, v := range want {
		if timescales[k] != v {
			t.Errorf("%s = %+v", k, timescales[k])
		}
	}
}

func TestDemoTxStillWorksThroughPool(t *testing.T) {
	gw := newFakeGW()
	gw.data["lged/pe1|Fn|x"] = "done"
	a := newH(&fakeLedger{})
	a.tx = poolTx(gw)
	req := httptest.NewRequest("POST", "/api/tx/Fn", strings.NewReader(`["x"]`))
	req.Host, req.RemoteAddr = "127.0.0.1:8090", "127.0.0.1:5000"
	req.Header.Set("X-PCBD-User", "lged/pe1")
	rec := httptest.NewRecorder()
	a.routes().ServeHTTP(rec, req)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"result":"done"}` || len(gw.subs) != 1 || gw.subs[0].Identity != "lged/pe1" {
		t.Fatal(rec.Code, rec.Body, gw.subs)
	}
}

func TestRunRejectsBadTimescale(t *testing.T) {
	if err := run([]string{"--timescale", "weekly"}); err == nil || !strings.Contains(err.Error(), "--timescale") {
		t.Fatal(err)
	}
}

func TestFakeGWTxResult(t *testing.T) {
	gw := newFakeGW()
	r, err := gw.Submit("lged/pe1", "Fn")
	if err != nil || r.Block != 1 || len(r.TxID) != 64 {
		t.Fatal(r, err)
	}
	if v, err := gw.Attribute("bppa/bidder1", "bidderId"); err != nil || v != "B001" {
		t.Fatal(v, err)
	}
}

func TestDemoTxRefusesNonLocalPeerAndTunnelTraffic(t *testing.T) {
	a := newH(&fakeLedger{})
	a.tx = func(string, string, []string) ([]byte, error) { t.Fatal("called"); return nil, nil }
	for name, mod := range map[string]func(*http.Request){
		"remote peer with a loopback Host": func(r *http.Request) { r.RemoteAddr = "203.0.113.9:1" },
		"tunnel header":                    func(r *http.Request) { r.Header.Set("Cf-Connecting-Ip", "203.0.113.9") },
	} {
		req := httptest.NewRequest("POST", "/api/tx/F", strings.NewReader(`[]`))
		req.Host, req.RemoteAddr = "localhost:8090", "127.0.0.1:5000"
		req.Header.Set("X-PCBD-User", "lged/pe1")
		mod(req)
		rec := httptest.NewRecorder()
		a.routes().ServeHTTP(rec, req)
		if rec.Code != 403 {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
}

func TestDemoPathServesNonRosterIdentitiesPortalPathDoesNot(t *testing.T) {
	p := newPool(fabric.Config{NetworkDir: t.TempDir()})
	defer p.Close()
	for _, id := range []string{"lged/toc2", "civil/public", "finance/ibas1", "lged/Admin"} {
		if _, err := p.SubmitDemo(id, "Fn"); err == nil || errors.Is(err, errNotServed) {
			t.Errorf("SubmitDemo(%q) = %v, want a connect error", id, err)
		}
		if _, err := p.Submit(id, "Fn"); !errors.Is(err, errNotServed) {
			t.Errorf("Submit(%q) = %v", id, err)
		}
	}
	if _, err := p.SubmitDemo("nosuchorg/x", "Fn"); err == nil {
		t.Fatal("malformed identity accepted")
	}
}

func TestPoolRefusesSessionsAfterClose(t *testing.T) {
	p := newPool(fabric.Config{NetworkDir: t.TempDir()})
	p.Close()
	if _, err := p.session("lged/pe1", ""); !errors.Is(err, errPoolClosed) {
		t.Fatal(err)
	}
	if _, err := p.Submit("lged/pe1", "Fn"); !errors.Is(err, errPoolClosed) {
		t.Fatal(err)
	}
}

func TestPoolFailedConnectDoesNotUseASlotOrBlockOthers(t *testing.T) {
	p := newPool(fabric.Config{NetworkDir: t.TempDir()})
	defer p.Close()
	for range maxSessions + 5 {
		if _, err := p.session("lged/pe1", ""); err == nil || strings.Contains(err.Error(), "too many") {
			t.Fatal(err)
		}
	}
	if len(p.sess) != 0 {
		t.Fatal("failed entries leaked", len(p.sess))
	}
	p.mu.Lock() // the pool mutex must not be held while one identity connects
	e := &poolEntry{}
	p.sess["lged/pe1@"] = e
	p.mu.Unlock()
	e.mu.Lock()
	done := make(chan struct{})
	go func() { _, _ = p.session("bppa/bidder1", ""); close(done) }()
	<-done // would deadlock if a slow identity blocked the others
	e.mu.Unlock()
}
