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

type fakeLedger struct {
	data map[string]string // "Fn|arg1|arg2" -> JSON
	errs map[string]string
	got  []string
}

func (f *fakeLedger) Evaluate(fn string, args ...string) ([]byte, error) {
	k := strings.Join(append([]string{fn}, args...), "|")
	f.got = append(f.got, k)
	if e, ok := f.errs[k]; ok {
		return nil, errors.New(e)
	}
	if v, ok := f.data[k]; ok {
		return []byte(v), nil
	}
	return nil, errors.New("not found: " + k)
}

const leakyBids = `[{"tenderID":"T1","bidderID":"B001","commitment":"c1","price":5,"status":"COMMITTED"},{"bidderID":"B002","commitment":"c2","status":"COMMITTED"},{"bidderID":"B003","commitment":"c3","status":"COMMITTED"}]`

func newH(f *fakeLedger) *api {
	a := &api{led: f, idx: map[string]*entry{}}
	a.idx["T2"] = &entry{event: "TenderPublished", dirty: true}
	a.idx["T1"] = &entry{event: "TenderPublished", dirty: true}
	return a
}

func get(a *api, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	a.routes().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec
}

func TestListTendersSorted(t *testing.T) {
	f := &fakeLedger{data: map[string]string{
		"GetTender|T1": `{"tenderID":"T1","title":"a","status":"OPENED","peMSP":"LGED","closingAt":5}`,
		"GetTender|T2": `{"tenderID":"T2","title":"b","status":"PUBLISHED","peMSP":"LGED","closingAt":6}`,
		"ListFlags|T1": `[{"code":"X","raisedAt":1},{"code":"Y","raisedAt":2}]`,
		"ListFlags|T2": `[]`,
	}}
	rec := get(newH(f), "/api/tenders")
	want := `[{"tenderID":"T1","title":"a","status":"OPENED","peMSP":"LGED","closingAt":5,"flagCount":2,"lastEvent":"TenderPublished"},{"tenderID":"T2","title":"b","status":"PUBLISHED","peMSP":"LGED","closingAt":6,"flagCount":0,"lastEvent":"TenderPublished"}]`
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestBidsHiddenBeforeOpened(t *testing.T) {
	for _, st := range []string{"PUBLISHED", "CLOSED", "FAILED"} {
		f := &fakeLedger{data: map[string]string{
			"GetTender|T1": `{"status":"` + st + `"}`,
			"ListBids|T1":  leakyBids, // a misbehaving ledger must not leak through
		}}
		rec := get(newH(f), "/api/tenders/T1/bids")
		b := rec.Body.String()
		if strings.Contains(b, "bidderID") || strings.Contains(b, "B00") || strings.Contains(b, "price") {
			t.Fatalf("%s leaked: %s", st, b)
		}
		if strings.TrimSpace(b) != `{"commitments":["c1","c2","c3"],"count":3}` {
			t.Fatalf("%s body %s", st, b)
		}
	}
}

func TestBidsPassThroughWhenOpened(t *testing.T) {
	f := &fakeLedger{data: map[string]string{
		"GetTender|T1": `{"status":"OPENED"}`,
		"ListBids|T1":  leakyBids,
	}}
	rec := get(newH(f), "/api/tenders/T1/bids")
	if strings.TrimSpace(rec.Body.String()) != leakyBids {
		t.Fatal(rec.Body)
	}
}

func TestSimpleReadsAndFlagsSorted(t *testing.T) {
	f := &fakeLedger{data: map[string]string{
		"GetTender|T1":                    `{"status":"OPENED"}`,
		"GetTender|T2":                    `{"status":"OPENED"}`,
		"ListFlags|T1":                    `[{"code":"A","raisedAt":1}]`,
		"ListFlags|T2":                    `[{"code":"B","raisedAt":9}]`,
		"ListComplaints|T1":               `[]`,
		"GetSeal|T1":                      `{"root":"r"}`,
		"GetInclusionProof|T1|c1":         `{"steps":[]}`,
		"VerifyInclusion|T1|c1|{\"a\":1}": `true`,
		"VerifyInclusion|T1|c2|{\"a\":1}": `false`,
	}}
	a := newH(f)
	if b := get(a, "/api/flags").Body.String(); !strings.HasPrefix(b, `[{"code":"B"`) {
		t.Fatal(b)
	}
	for _, p := range []string{"/api/tenders/T1", "/api/tenders/T1/flags", "/api/tenders/T1/complaints", "/api/tenders/T1/seal", "/api/tenders/T1/proof?commitment=c1"} {
		if r := get(a, p); r.Code != 200 {
			t.Fatal(p, r.Code, r.Body)
		}
	}
	if r := get(a, "/api/tenders/T1/proof"); r.Code != 400 {
		t.Fatal(r.Code)
	}
	for c, want := range map[string]string{"c1": `{"included":true}`, "c2": `{"included":false}`} {
		rec := httptest.NewRecorder()
		a.routes().ServeHTTP(rec, httptest.NewRequest("POST", "/api/verify",
			strings.NewReader(`{"tenderID":"T1","commitment":"`+c+`","proof":{"a":1}}`)))
		if strings.TrimSpace(rec.Body.String()) != want {
			t.Fatal(rec.Body)
		}
	}
	rec := httptest.NewRecorder()
	a.routes().ServeHTTP(rec, httptest.NewRequest("POST", "/api/verify", strings.NewReader(`{`)))
	if rec.Code != 400 {
		t.Fatal(rec.Code)
	}
}

func TestVerifyBodyLimit(t *testing.T) {
	rec := httptest.NewRecorder()
	a := newH(&fakeLedger{})
	a.routes().ServeHTTP(rec, httptest.NewRequest("POST", "/api/verify", strings.NewReader(`{"proof":"`+strings.Repeat("a", maxBody+10)+`"}`)))
	if rec.Code != 400 && rec.Code != 413 {
		t.Fatal(rec.Code)
	}
}

func TestTxEndpointDisabledByDefault(t *testing.T) {
	rec := httptest.NewRecorder()
	newH(&fakeLedger{}).routes().ServeHTTP(rec, httptest.NewRequest("POST", "/api/tx/Foo", strings.NewReader(`[]`)))
	if rec.Code != 404 {
		t.Fatal(rec.Code)
	}
}

func TestTxEndpointWhenEnabled(t *testing.T) {
	a := newH(&fakeLedger{})
	var gotUser, gotFn string
	a.tx = func(user, fn string, args []string) ([]byte, error) {
		gotUser, gotFn = user, fn
		if fn == "Bad" {
			return nil, errors.New("rpc: boom")
		}
		return []byte("ok"), nil
	}
	do := func(host, fn, user string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/tx/"+fn, strings.NewReader(`["x"]`))
		req.Host, req.RemoteAddr = host, "127.0.0.1:5000"
		if user != "" {
			req.Header.Set("X-PCBD-User", user)
		}
		rec := httptest.NewRecorder()
		a.routes().ServeHTTP(rec, req)
		return rec
	}
	if r := do("127.0.0.1:8090", "Ok", "lged/pe1"); r.Code != 200 || gotUser != "lged/pe1" || gotFn != "Ok" ||
		strings.TrimSpace(r.Body.String()) != `{"result":"ok"}` {
		t.Fatal(r.Code, r.Body)
	}
	if r := do("127.0.0.1:8090", "Bad", "lged/pe1"); r.Code != 400 || !strings.Contains(r.Body.String(), `"error"`) {
		t.Fatal(r.Code, r.Body)
	}
	if r := do("127.0.0.1:8090", "Ok", ""); r.Code != 400 {
		t.Fatal(r.Code)
	}
	if r := do("evil.example:8090", "Ok", "lged/pe1"); r.Code != 403 { // DNS rebinding guard
		t.Fatal(r.Code)
	}
}

func TestUnknownTender404(t *testing.T) {
	f := &fakeLedger{errs: map[string]string{"GetTender|NOPE": "tender NOPE not found"}}
	for _, p := range []string{"/api/tenders/NOPE", "/api/tenders/NOPE/bids"} {
		if r := get(newH(f), p); r.Code != 404 {
			t.Fatal(p, r.Code)
		}
	}
}

func TestLedgerErrorIs502(t *testing.T) {
	f := &fakeLedger{errs: map[string]string{"GetTender|T1": "boom"}}
	if r := get(newH(f), "/api/tenders/T1"); r.Code != http.StatusBadGateway {
		t.Fatal(r.Code)
	}
}

func TestSecurityHeadersAndUI(t *testing.T) {
	rec := get(newH(&fakeLedger{}), "/")
	h := rec.Header()
	if !strings.Contains(h.Get("Content-Security-Policy"), "default-src 'self'") ||
		!strings.Contains(h.Get("Content-Security-Policy"), "frame-ancestors 'none'") ||
		h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(h)
	}
	if !strings.Contains(rec.Body.String(), "<title>ProcureChain-BD public portal") || strings.Contains(rec.Body.String(), "<script>") {
		t.Fatal(rec.Body)
	}
	if r := get(newH(&fakeLedger{}), "/app.js"); r.Code != 200 {
		t.Fatal(r.Code)
	}
}

func TestCheckListen(t *testing.T) {
	for addr, public := range map[string]bool{"127.0.0.1:8090": false, "localhost:1": false, "[::1]:1": false, "0.0.0.0:1": true, ":8090": true, "10.0.0.5:1": true} {
		if err := checkListen(addr, false); (err != nil) != public {
			t.Errorf("%s without --public: err=%v", addr, err)
		}
		if err := checkListen(addr, true); err != nil {
			t.Errorf("%s with --public: %v", addr, err)
		}
	}
	if checkListen("bad", false) == nil {
		t.Error("bad addr accepted")
	}
}

func TestTrackIndexesOnlyPublishedTenders(t *testing.T) {
	a := &api{idx: map[string]*entry{}}
	a.track("BidCommitted", []byte(`{"tenderID":"X"}`), "", 0) // unknown tender: ignored
	a.track("TenderPublished", []byte(`{"tenderID":"X"}`), "", 0)
	a.track("BidCommitted", []byte(`{"tenderID":"X"}`), "", 0)
	a.track("BidderRegistered", []byte(`{"bidderID":"B1"}`), "", 0)
	a.track("TenderPublished", []byte(`junk`), "", 0)
	if len(a.idx) != 1 || a.idx["X"].event != "BidCommitted" || !a.idx["X"].dirty {
		t.Fatal(a.idx)
	}
}

func TestRunRejectsUnsafeFlags(t *testing.T) {
	for _, args := range [][]string{{"--listen", "0.0.0.0:1"}, {"--listen", "0.0.0.0:1", "--public", "--demo-actors"}, {"--bogus"}} {
		if run(args) == nil {
			t.Errorf("%v accepted", args)
		}
	}
}

func TestTxRunnerConnectFailure(t *testing.T) {
	tx := poolTx(newPool(fabric.Config{NetworkDir: t.TempDir()}))
	if _, err := tx("lged/pe1", "Fn", nil); err == nil || errors.Is(err, errNotServed) {
		t.Fatalf("expected a connect error for an unenrolled user, got %v", err)
	}
}

func TestFailClassification(t *testing.T) {
	code := func(err error) int {
		rec := httptest.NewRecorder()
		fail(rec, err)
		if strings.Contains(rec.Body.String(), "10.0.0.1") {
			t.Fatal("gateway detail leaked")
		}
		return rec.Code
	}
	if c := code(status.Error(codes.Aborted, "role not allowed")); c != 400 {
		t.Fatal(c)
	}
	if c := code(status.Error(codes.Unavailable, "dial 10.0.0.1:7051")); c != 502 {
		t.Fatal(c)
	}
}

func TestVerifyRequiresAllFields(t *testing.T) {
	for _, b := range []string{`{"commitment":"c","proof":{}}`, `{"tenderID":"T","proof":{}}`, `{"tenderID":"T","commitment":"c"}`} {
		rec := httptest.NewRecorder()
		newH(&fakeLedger{}).routes().ServeHTTP(rec, httptest.NewRequest("POST", "/api/verify", strings.NewReader(b)))
		if rec.Code != 400 {
			t.Fatal(b, rec.Code)
		}
	}
}

func TestListSkipsBadTenderAndCaches(t *testing.T) {
	f := &fakeLedger{data: map[string]string{
		"GetTender|T1": `{"status":"OPENED"}`, "ListFlags|T1": `[]`,
	}} // T2 missing: fails to load
	a := newH(f)
	for i := 0; i < 3; i++ {
		if r := get(a, "/api/tenders"); r.Code != 200 || strings.Contains(r.Body.String(), "T2") || !strings.Contains(r.Body.String(), "T1") {
			t.Fatal(r.Code, r.Body)
		}
	}
	n := 0
	for _, g := range f.got {
		if g == "GetTender|T1" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("T1 loaded %d times, want 1 (cached)", n)
	}
}

func TestTxRejectsBadIdentity(t *testing.T) {
	a := newH(&fakeLedger{})
	a.tx = func(string, string, []string) ([]byte, error) { t.Fatal("called"); return nil, nil }
	for _, u := range []string{"nosuchorg/x", "lged/../x", "lged"} {
		req := httptest.NewRequest("POST", "/api/tx/F", strings.NewReader(`[]`))
		req.Host, req.RemoteAddr = "127.0.0.1:8090", "127.0.0.1:5000"
		req.Header.Set("X-PCBD-User", u)
		rec := httptest.NewRecorder()
		a.routes().ServeHTTP(rec, req)
		if rec.Code != 400 {
			t.Fatal(u, rec.Code)
		}
	}
}

// With Referrer-Policy no-referrer browsers send "Origin: null" on form posts, which sameOrigin rejects.
func TestSecureKeepsOriginForFormPosts(t *testing.T) {
	rec := httptest.NewRecorder()
	secure(http.NotFoundHandler()).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if got := rec.Header().Get("Referrer-Policy"); got != "same-origin" {
		t.Errorf("Referrer-Policy = %q, want same-origin", got)
	}
}
