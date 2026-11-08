package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	mu          sync.Mutex
	calls       []call
	results     map[string]string
	errs        map[string]error
	failOnce    map[string]error               // returned once, then cleared
	onSubmitErr func(fn string, args []string) // called when a submit returns an error (models an ambiguous failure)
	closed      bool
	bids        map[string]string // "tender|bidder" -> Bid JSON, written by RecordBidSecurity
}

func newFake() *fakeLedger {
	return &fakeLedger{results: map[string]string{"?GetBid": `{"securityRef":""}`, "?GetTender": `{"performanceSecurityRef":""}`},
		errs: map[string]error{}, failOnce: map[string]error{}, bids: map[string]string{}}
}

func (f *fakeLedger) rec(orgs []string, fn string, args []string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{orgs, fn, args})
	if e := f.failOnce[fn]; e != nil {
		delete(f.failOnce, fn)
		if f.onSubmitErr != nil {
			f.onSubmitErr(fn, args)
		}
		return nil, e
	}
	if e := f.errs[fn]; e != nil {
		if f.onSubmitErr != nil && !strings.HasPrefix(fn, "?") {
			f.onSubmitErr(fn, args)
		}
		return nil, e
	}
	if fn == "RecordBidSecurity" { // the chaincode marks the bid verified
		f.bids[args[0]+"|"+args[1]] = fmt.Sprintf(`{"securityVerified":true,"securityRef":%q}`, args[2])
	}
	if b, ok := f.bids[strings.Join(args, "|")]; ok && fn == "?GetBid" {
		return []byte(b), nil
	}
	return []byte(f.results[fn]), nil
}
func (f *fakeLedger) SubmitContext(ctx context.Context, fn string, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return f.rec(nil, fn, args)
}
func (f *fakeLedger) SubmitWithOrgsContext(ctx context.Context, orgs []string, fn string, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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

// submits returns the transactions (not the queries) in order.
func (f *fakeLedger) submits() []call {
	var out []call
	for _, c := range f.snapshot() {
		if !strings.HasPrefix(c.fn, "?") {
			out = append(out, c)
		}
	}
	return out
}

var t0 = time.Unix(1_800_000_000, 0)

func testBank(t *testing.T, l ledger, endorsers ...string) (*bank, *httptest.Server, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	key, err := loadOrCreateKey(dir, "bank")
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "attestations.jsonl")
	b, err := newBank(l, key, logPath, filepath.Join(dir, "attestations"), endorsers, func() time.Time { return t0 })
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
	c := f.submits()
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
	if n := len(f.submits()); n != 2 {
		t.Fatalf("%d submits, want 2", n)
	}
}

func TestDuplicateSurvivesRestart(t *testing.T) {
	f := newFake()
	b, srv, dir := testBank(t, f)
	post(t, srv.URL+"/guarantees", g1)
	b2, err := newBank(f, b.key, b.logPath, b.attDir, nil, func() time.Time { return t0 })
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
	v := &jws.Verifier{Pub: &b.key.PublicKey, Kid: jws.BankKid, Now: func() time.Time { return t0.Add(time.Second) }}
	var att jws.Attestation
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
	c := f.submits()[0]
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
	if c := f.submits()[0]; c.orgs != nil || c.fn != "RecordPerformanceSecurity" {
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
		"bad tender":    `{"tenderID":"a|b","bidderID":"B","amount":1,"validUntil":1}`,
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
		"bad tender": `{"tenderID":"a|b","amount":1}`,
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
	if _, err := newBank(newFake(), nil, p, filepath.Join(t.TempDir(), "a"), nil, time.Now); err == nil {
		t.Fatal("corrupt log accepted")
	}
}

func TestKeyFileIsPrivateAndStable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	k1, err := loadOrCreateKey(dir, "bank")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(filepath.Join(dir, "bank-es256.key.pem"))
	ds, _ := os.Stat(dir)
	if st.Mode().Perm() != 0o600 || ds.Mode().Perm() != 0o700 {
		t.Fatalf("modes %v %v", st.Mode().Perm(), ds.Mode().Perm())
	}
	k2, err := loadOrCreateKey(dir, "bank")
	if err != nil || !k1.Equal(k2) {
		t.Fatalf("key changed on reload: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "bank-es256.pub.pem")); err != nil {
		t.Fatal(err)
	}
	// a key readable by others is refused
	os.Chmod(filepath.Join(dir, "bank-es256.key.pem"), 0o644)
	if _, err := loadOrCreateKey(dir, "bank"); err == nil {
		t.Fatal("group-readable key accepted")
	}
	os.Chmod(filepath.Join(dir, "bank-es256.key.pem"), 0o600)
	// garbage and wrong key types are refused
	os.WriteFile(filepath.Join(dir, "bank-es256.key.pem"), []byte("junk"), 0o600)
	if _, err := loadOrCreateKey(dir, "bank"); err == nil {
		t.Fatal("junk key accepted")
	}
	os.WriteFile(filepath.Join(dir, "bank-es256.key.pem"), []byte("-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"), 0o600)
	if _, err := loadOrCreateKey(dir, "bank"); err == nil {
		t.Fatal("bad DER accepted")
	}
}

func TestJWSFileIsStoredPrivatelyAndVerifies(t *testing.T) {
	f := newFake()
	b, srv, _ := testBank(t, f)
	_, out := post(t, srv.URL+"/guarantees", g1)
	p := filepath.Join(b.attDir, "BG-1.jws")
	data, err := os.ReadFile(p)
	if err != nil || string(data) != out["jws"] {
		t.Fatalf("stored JWS %v", err)
	}
	st, _ := os.Stat(p)
	ds, _ := os.Stat(b.attDir)
	if st.Mode().Perm() != 0o600 || ds.Mode().Perm() != 0o700 {
		t.Fatalf("modes %v %v", st.Mode().Perm(), ds.Mode().Perm())
	}
	v := &jws.Verifier{Pub: &b.key.PublicKey, Kid: jws.BankKid, Archive: true, Now: func() time.Time { return t0.Add(24 * time.Hour) }}
	if err := v.Verify(string(data), nil); err != nil {
		t.Fatal(err)
	}
}

func TestLedgerAlreadyHoldsAttestationIs409WithExistingRef(t *testing.T) {
	f := newFake()
	f.results["?GetBid"] = `{"securityVerified":true,"securityRef":"BG-9.abc"}`
	_, srv, _ := testBank(t, f)
	code, out := post(t, srv.URL+"/guarantees", g1)
	if code != http.StatusConflict || out["existing"] != "BG-9.abc" {
		t.Fatalf("%d %v", code, out)
	}
	if len(f.submits()) != 0 {
		t.Fatal("re-issued although the ledger holds a guarantee")
	}
	f2 := newFake()
	f2.results["?GetTender"] = `{"performanceSecurityRef":"PS-3.def"}`
	_, srv2, _ := testBank(t, f2)
	if code, out := post(t, srv2.URL+"/performance-securities", `{"tenderID":"DEMO-A","amount":1}`); code != http.StatusConflict || out["existing"] != "PS-3.def" {
		t.Fatalf("%d %v", code, out)
	}
}

func TestLedgerReadFailureIs502(t *testing.T) {
	f := newFake()
	f.errs["?GetBid"] = errors.New("peer down")
	_, srv, _ := testBank(t, f)
	if code, _ := post(t, srv.URL+"/guarantees", g1); code != http.StatusBadGateway {
		t.Fatal(code)
	}
	delete(f.errs, "?GetBid")
	f.results["?GetBid"] = "junk"
	if code, _ := post(t, srv.URL+"/guarantees", g1); code != http.StatusBadGateway {
		t.Fatal(code)
	}
}

func TestAmbiguousSubmitThatCommittedCountsAsSuccess(t *testing.T) {
	f := newFake()
	f.failOnce["RecordBidSecurity"] = errors.New("commit status timeout")
	f.onSubmitErr = func(fn string, args []string) { // the transaction did commit
		f.results["?GetBid"] = fmt.Sprintf(`{"securityVerified":true,"securityRef":%q}`, args[2])
	}
	b, srv, _ := testBank(t, f)
	code, out := post(t, srv.URL+"/guarantees", g1)
	if code != 200 || out["txStatus"] != "VALID" {
		t.Fatalf("%d %v", code, out)
	}
	if _, err := os.Stat(filepath.Join(b.attDir, "BG-1.jws")); err != nil {
		t.Fatal("the JWS of a committed transaction was deleted")
	}
	if code, _ := post(t, srv.URL+"/guarantees", g1); code != http.StatusConflict {
		t.Fatalf("second: %d", code)
	}
}

func TestFailedSubmitRemovesStoredJWS(t *testing.T) {
	f := newFake()
	f.errs["RecordBidSecurity"] = errors.New("rejected")
	b, srv, _ := testBank(t, f)
	post(t, srv.URL+"/guarantees", g1)
	if _, err := os.Stat(filepath.Join(b.attDir, "BG-1.jws")); err == nil {
		t.Fatal("orphan JWS left behind")
	}
}

func TestLogFailureIsFatalForTheRequest(t *testing.T) {
	f := newFake()
	b, srv, dir := testBank(t, f)
	b.logPath = dir // a directory: the append fails
	code, out := post(t, srv.URL+"/guarantees", g1)
	if code != http.StatusInternalServerError || out["jws"] != "" || !strings.Contains(out["error"], "log failed") {
		t.Fatalf("%d %v", code, out)
	}
	if code, _ := post(t, srv.URL+"/guarantees", g1); code != http.StatusConflict {
		t.Fatalf("retry: %d", code)
	}
}

func TestCancelledRequestDoesNotSubmit(t *testing.T) {
	f := newFake()
	b, _, _ := testBank(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest("POST", "/guarantees", strings.NewReader(g1)).WithContext(ctx)
	rec := httptest.NewRecorder()
	b.handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("code %d", rec.Code)
	}
	if _, err := os.Stat(b.logPath); err == nil {
		t.Fatal("logged")
	}
}

func TestChaincodeIDRule(t *testing.T) {
	long := strings.Repeat("a", 100)
	for _, id := range []string{"T/2026", long, "Tender 1", "টেন্ডার-১", strings.Repeat("a", 128)} {
		if !validID(id) {
			t.Errorf("%q rejected", id)
		}
	}
	for _, id := range []string{"", "a|b", "a\nb", "a\x00b", strings.Repeat("a", 129), "\xff\xfe"} {
		if validID(id) {
			t.Errorf("%q accepted", id)
		}
	}
	f := newFake()
	_, srv, _ := testBank(t, f)
	for _, tender := range []string{"T/2026", long} {
		body := fmt.Sprintf(`{"tenderID":%q,"bidderID":"B001","amount":1,"validUntil":1}`, tender)
		if code, _ := post(t, srv.URL+"/guarantees", body); code != 200 {
			t.Errorf("%q: %d", tender, code)
		}
	}
	if code, _ := post(t, srv.URL+"/guarantees", `{"tenderID":"a|b","bidderID":"B001","amount":1,"validUntil":1}`); code != 400 {
		t.Error("pipe accepted")
	}
}

func TestAmbiguousFailureNeverReusesSerial(t *testing.T) {
	f := newFake()
	f.failOnce["RecordBidSecurity"] = errors.New("commit status timeout")
	f.onSubmitErr = func(fn string, args []string) { f.errs["?GetBid"] = errors.New("peer down") } // the re-read fails too
	b, srv, _ := testBank(t, f)
	if code, _ := post(t, srv.URL+"/guarantees", g1); code != http.StatusBadGateway {
		t.Fatalf("ambiguous failure: %d", code)
	}
	if _, err := os.Stat(filepath.Join(b.attDir, "BG-1.jws")); err != nil {
		t.Fatal("the possibly committed JWS was removed")
	}
	delete(f.errs, "?GetBid")
	code, out := post(t, srv.URL+"/guarantees", g1)
	if code != 200 || out["ref"] != "BG-2" {
		t.Fatalf("next issue: %d %v (serial reused or 500)", code, out)
	}
}

// After AmendTender (or withdraw/resubmit) the bid keeps its old securityRef but securityVerified is
// false: the bank must issue a new guarantee, also when its own log already holds the (tender, bidder).
func TestReissuesWhenBidSecurityNoLongerVerified(t *testing.T) {
	f := newFake()
	_, srv, _ := testBank(t, f)
	if code, _ := post(t, srv.URL+"/guarantees", g1); code != 200 {
		t.Fatal(code)
	}
	f.mu.Lock()
	f.bids["DEMO-A|B001"] = `{"securityVerified":false,"securityRef":"BG-1.old","securityAmount":10000}`
	f.mu.Unlock()
	code, out := post(t, srv.URL+"/guarantees", g1)
	if code != 200 || out["ref"] != "BG-2" {
		t.Fatalf("re-issue: %d %v", code, out)
	}
	if code, _ := post(t, srv.URL+"/guarantees", g1); code != http.StatusConflict {
		t.Fatalf("verified again: %d", code)
	}
}
