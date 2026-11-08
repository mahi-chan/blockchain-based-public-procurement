package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"pcbd/internal/jws"
)

type call struct {
	orgs []string
	fn   string
	args []string
}

type fakeLedger struct {
	mu      sync.Mutex
	calls   []call
	results map[string]string
	errs    map[string]error
	closed  bool
}

func newFake() *fakeLedger {
	return &fakeLedger{results: map[string]string{}, errs: map[string]error{}}
}

func (f *fakeLedger) rec(orgs []string, fn string, args []string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{orgs, fn, args})
	if e := f.errs[fn]; e != nil {
		return nil, e
	}
	return []byte(f.results[fn]), nil
}
func (f *fakeLedger) Submit(fn string, args ...string) ([]byte, error) { return f.rec(nil, fn, args) }
func (f *fakeLedger) SubmitWithOrgs(orgs []string, fn string, args ...string) ([]byte, error) {
	return f.rec(orgs, fn, args)
}
func (f *fakeLedger) Evaluate(fn string, args ...string) ([]byte, error) {
	return f.rec(nil, "?"+fn, args)
}
func (f *fakeLedger) Close() { f.closed = true }
func (f *fakeLedger) snapshot() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]call(nil), f.calls...)
}

var t0 = time.Unix(1_800_000_000, 0)

func testBank(t *testing.T, l ledger, endorsers ...string) (*bank, *httptest.Server, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	key, err := loadOrCreateKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "attestations.jsonl")
	b, err := newBank(l, key, logPath, endorsers, func() time.Time { return t0 })
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(b.handler())
	t.Cleanup(srv.Close)
	return b, srv, dir
}

func post(t *testing.T, url, body string) (int, map[string]string) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

const g1 = `{"tenderID":"DEMO-A","bidderID":"B001","amount":10000,"validUntil":1900000000}`

func TestGuaranteeSubmitsRecordBidSecurity(t *testing.T) {
	f := newFake()
	_, srv, _ := testBank(t, f)
	code, out := post(t, srv.URL+"/guarantees", g1)
	if code != 200 || out["ref"] != "BG-1" || out["txStatus"] != "VALID" {
		t.Fatalf("%d %v", code, out)
	}
	c := f.snapshot()
	if len(c) != 1 || c[0].fn != "RecordBidSecurity" || len(c[0].args) != 5 {
		t.Fatalf("calls %+v", c)
	}
	a := c[0].args
	sum := sha256.Sum256([]byte(out["jws"]))
	wantRef := "BG-1." + hex.EncodeToString(sum[:])
	if a[0] != "DEMO-A" || a[1] != "B001" || a[2] != wantRef || a[3] != "10000" || a[4] != "1900000000" {
		t.Fatalf("args %v, want ref %s", a, wantRef)
	}
	if out["chainRef"] != wantRef {
		t.Fatalf("chainRef %s", out["chainRef"])
	}
	if strings.Contains(a[2], "eyJ") {
		t.Fatal("the raw JWS document went on chain")
	}
}

func TestDuplicateGuaranteeIs409(t *testing.T) {
	f := newFake()
	_, srv, _ := testBank(t, f)
	if code, _ := post(t, srv.URL+"/guarantees", g1); code != 200 {
		t.Fatal(code)
	}
	if code, _ := post(t, srv.URL+"/guarantees", g1); code != http.StatusConflict {
		t.Fatalf("duplicate: %d", code)
	}
	if code, out := post(t, srv.URL+"/guarantees", strings.Replace(g1, "B001", "B002", 1)); code != 200 || out["ref"] != "BG-2" {
		t.Fatalf("other bidder: %d %v", code, out)
	}
	if n := len(f.snapshot()); n != 2 {
		t.Fatalf("%d submits, want 2", n)
	}
}

func TestDuplicateSurvivesRestart(t *testing.T) {
	f := newFake()
	b, srv, dir := testBank(t, f)
	post(t, srv.URL+"/guarantees", g1)
	b2, err := newBank(f, b.key, b.logPath, nil, func() time.Time { return t0 })
	if err != nil {
		t.Fatal(err)
	}
	srv2 := httptest.NewServer(b2.handler())
	defer srv2.Close()
	if code, _ := post(t, srv2.URL+"/guarantees", g1); code != http.StatusConflict {
		t.Fatalf("after restart: %d", code)
	}
	if code, out := post(t, srv2.URL+"/guarantees", strings.Replace(g1, "B001", "B002", 1)); code != 200 || out["ref"] != "BG-2" {
		t.Fatalf("serial restarted: %d %v", code, out)
	}
	info, _ := os.Stat(b.logPath)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("log mode %v", info.Mode().Perm())
	}
	_ = dir
}

func TestLedgerFailureIsNotRecorded(t *testing.T) {
	f := newFake()
	f.errs["RecordBidSecurity"] = errors.New("bid is REVEALED, COMMITTED required")
	b, srv, _ := testBank(t, f)
	code, out := post(t, srv.URL+"/guarantees", g1)
	if code != http.StatusBadGateway || !strings.Contains(out["error"], "COMMITTED required") {
		t.Fatalf("%d %v", code, out)
	}
	if _, err := os.Stat(b.logPath); err == nil {
		t.Fatal("a failed submit was logged")
	}
	delete(f.errs, "RecordBidSecurity")
	if code, out := post(t, srv.URL+"/guarantees", g1); code != 200 || out["ref"] != "BG-1" {
		t.Fatalf("retry after failure: %d %v", code, out)
	}
}

func TestAttestationVerifiesWithOracleKey(t *testing.T) {
	f := newFake()
	b, srv, _ := testBank(t, f)
	_, out := post(t, srv.URL+"/guarantees", g1)
	v := &jws.Verifier{Pub: &b.key.PublicKey, Kid: bankKid, Now: func() time.Time { return t0.Add(time.Second) }}
	var att attestation
	if err := v.Verify(out["jws"], &att); err != nil {
		t.Fatal(err)
	}
	if att.Iss != "BankOracleMSP" || att.Sub != "BG-1" || att.TenderID != "DEMO-A" || att.BidderID != "B001" ||
		att.Amount != 10000 || att.ValidUntil != 1900000000 || att.Exp != att.Iat+600 || att.Jti == "" {
		t.Fatalf("claims %+v", att)
	}
	if err := v.Verify(out["jws"], nil); err == nil {
		t.Fatal("replayed attestation accepted")
	}
	// the log holds the same token, and the attestation names no person
	raw, _ := os.ReadFile(b.logPath)
	if !strings.Contains(string(raw), out["jws"]) || strings.Contains(string(raw), "PRIVATE") {
		t.Fatal("log content")
	}
}

func TestPerformanceSecurityUsesEndorsers(t *testing.T) {
	f := newFake()
	_, srv, _ := testBank(t, f, "lged", "bppa", "cag")
	code, out := post(t, srv.URL+"/performance-securities", `{"tenderID":"DEMO-A","amount":70000}`)
	if code != 200 || out["ref"] != "PS-1" {
		t.Fatalf("%d %v", code, out)
	}
	c := f.snapshot()[0]
	if c.fn != "RecordPerformanceSecurity" || strings.Join(c.orgs, ",") != "lged,bppa,cag" ||
		len(c.args) != 3 || c.args[0] != "DEMO-A" || !strings.HasPrefix(c.args[1], "PS-1.") || c.args[2] != "70000" {
		t.Fatalf("call %+v", c)
	}
	if code, _ := post(t, srv.URL+"/performance-securities", `{"tenderID":"DEMO-A","amount":70000}`); code != http.StatusConflict {
		t.Fatalf("duplicate performance security: %d", code)
	}
}

func TestPerformanceSecurityDefaultsToGatewayDiscovery(t *testing.T) {
	f := newFake()
	_, srv, _ := testBank(t, f)
	post(t, srv.URL+"/performance-securities", `{"tenderID":"DEMO-A","amount":70000}`)
	if c := f.snapshot()[0]; c.orgs != nil || c.fn != "RecordPerformanceSecurity" {
		t.Fatalf("call %+v", c)
	}
	f.errs["RecordPerformanceSecurity"] = errors.New("boom")
	if code, _ := post(t, srv.URL+"/performance-securities", `{"tenderID":"X","amount":1}`); code != http.StatusBadGateway {
		t.Fatal(code)
	}
}

func TestBadRequests(t *testing.T) {
	f := newFake()
	_, srv, _ := testBank(t, f)
	for name, body := range map[string]string{
		"not json":      `nope`,
		"unknown field": `{"tenderID":"A","bidderID":"B","amount":1,"validUntil":1,"x":1}`,
		"trailing":      g1 + g1,
		"bad tender":    `{"tenderID":"../x","bidderID":"B","amount":1,"validUntil":1}`,
		"bad bidder":    `{"tenderID":"A","bidderID":"","amount":1,"validUntil":1}`,
		"zero amount":   `{"tenderID":"A","bidderID":"B","amount":0,"validUntil":1}`,
		"huge amount":   `{"tenderID":"A","bidderID":"B","amount":1000000000000001,"validUntil":1}`,
		"no validity":   `{"tenderID":"A","bidderID":"B","amount":1}`,
		"too large":     `{"tenderID":"` + strings.Repeat("a", 5000) + `"}`,
	} {
		if code, _ := post(t, srv.URL+"/guarantees", body); code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, code)
		}
	}
	for name, body := range map[string]string{
		"bad tender": `{"tenderID":"a b","amount":1}`,
		"no amount":  `{"tenderID":"A"}`,
		"not json":   `[`,
	} {
		if code, _ := post(t, srv.URL+"/performance-securities", body); code != http.StatusBadRequest {
			t.Errorf("perf %s: %d", name, code)
		}
	}
	if len(f.snapshot()) != 0 {
		t.Fatal("a bad request reached the ledger")
	}
	resp, _ := http.Get(srv.URL + "/guarantees")
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", resp.StatusCode)
	}
	resp, _ = http.Get(srv.URL + "/healthz")
	if resp.StatusCode != 200 {
		t.Fatal("healthz")
	}
}

func TestNewBankRejectsCorruptLog(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "log")
	os.WriteFile(p, []byte("not json\n"), 0o600)
	if _, err := newBank(newFake(), nil, p, nil, time.Now); err == nil {
		t.Fatal("corrupt log accepted")
	}
}

func TestKeyFileIsPrivateAndStable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	k1, err := loadOrCreateKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(filepath.Join(dir, keyFile))
	ds, _ := os.Stat(dir)
	if st.Mode().Perm() != 0o600 || ds.Mode().Perm() != 0o700 {
		t.Fatalf("modes %v %v", st.Mode().Perm(), ds.Mode().Perm())
	}
	k2, err := loadOrCreateKey(dir)
	if err != nil || !k1.Equal(k2) {
		t.Fatalf("key changed on reload: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, pubFile)); err != nil {
		t.Fatal(err)
	}
	// a key readable by others is refused
	os.Chmod(filepath.Join(dir, keyFile), 0o644)
	if _, err := loadOrCreateKey(dir); err == nil {
		t.Fatal("group-readable key accepted")
	}
	os.Chmod(filepath.Join(dir, keyFile), 0o600)
	// garbage and wrong key types are refused
	os.WriteFile(filepath.Join(dir, keyFile), []byte("junk"), 0o600)
	if _, err := loadOrCreateKey(dir); err == nil {
		t.Fatal("junk key accepted")
	}
	os.WriteFile(filepath.Join(dir, keyFile), []byte("-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"), 0o600)
	if _, err := loadOrCreateKey(dir); err == nil {
		t.Fatal("bad DER accepted")
	}
}

func TestRunBankServesTLSOnLoopbackAndShutsDown(t *testing.T) {
	f := newFake()
	var out lockedBuf
	state := filepath.Join(t.TempDir(), "state")
	d := deps{getenv: func(string) string { return "" }, stdout: &out, stderr: io.Discard, now: time.Now,
		connect: func(string, string) (ledger, eventSource, error) { return f, nil, nil }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int)
	go func() { done <- run(ctx, []string{"bank", "--listen", "127.0.0.1:0", "--state-dir", state}, d) }()
	addr := waitListening(t, &out)
	client := tlsClient(t, filepath.Join(state, "bank-tls.crt"))
	resp, err := client.Post("https://"+addr+"/guarantees", "application/json", bytes.NewReader([]byte(g1)))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"BG-1"`) {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	// plain HTTP is not served
	if r, err := http.Get("http://" + addr + "/healthz"); err == nil {
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode == 200 {
			t.Fatalf("plain HTTP answered: %s", b)
		}
	}
	cancel()
	select {
	case rc := <-done:
		if rc != 0 {
			t.Fatalf("exit %d", rc)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no graceful shutdown")
	}
	if !f.closed {
		t.Fatal("session not closed")
	}
}
