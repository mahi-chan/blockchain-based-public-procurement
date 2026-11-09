package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"pcbd/internal/fabric"
	"regexp"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"pcbd/internal/opening"
	"pcbd/internal/procure"
)

func publishForm() url.Values {
	return url.Values{"title": {"Road"}, "method": {"RFQ"}, "estimate": {"1000000"}, "bidSecurity": {"10000"}, "minBidders": {"3"}, "periodDays": {"10"}}
}

func publishedTender(t *testing.T, p *portal, gw *fakeGW) (id string) {
	t.Helper()
	if rec := p.act(t, "lged/pe1", "/act/publish", publishForm()); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body)
	}
	return gw.subs[len(gw.subs)-1].Args[0]
}

func TestPublishDealsSharesAndPublishes(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	rec := p.act(t, "lged/pe1", "/act/publish", publishForm())
	if rec.Code != 303 || len(gw.subs) != 1 {
		t.Fatal(rec.Code, rec.Body, gw.subs)
	}
	s := gw.subs[0]
	id := s.Args[0]
	if s.Identity != "lged/pe1" || s.Fn != "PublishTender" || !regexp.MustCompile(`^T-\d{8}-[0-9A-F]{4}$`).MatchString(id) || s.Args[1] != "Road" || s.Args[2] != "RFQ" {
		t.Fatalf("%+v", s)
	}
	now := p.now().Unix()
	if closing := atoiMust(t, s.Args[7]); closing-now != 10*20+30 || atoiMust(t, s.Args[8])-closing != 20 || s.Args[5] != "10000" || s.Args[6] != "3" {
		t.Fatalf("times %v", s.Args)
	}
	dir := filepath.Join(p.st.root, "shares", id)
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(files) != 6 {
		t.Fatalf("share files: %v", files)
	}
	for _, f := range files {
		if fi, _ := os.Stat(f); fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v", f, fi.Mode())
		}
	}
	meta, err := p.readMeta(id)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := p.ipfs.Cat(meta.DocCID)
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(doc); hex.EncodeToString(sum[:]) != s.Args[3] {
		t.Fatal("docHash does not match the document in IPFS")
	}
	var td procure.TenderDocument
	if json.Unmarshal(doc, &td) != nil || td.OpeningKey.TenderID != id || td.OpeningKey.Threshold != 3 || len(td.OpeningKey.Holders) != 5 {
		t.Fatalf("%+v", td)
	}
	pj, _ := os.ReadFile(filepath.Join(dir, "public.json"))
	if h, _ := opening.KeyHash(td.OpeningKey); meta.KeyHash != h || hex.EncodeToString(func() []byte { x := sha256.Sum256(pj); return x[:] }()) != h {
		t.Fatal("key hash mismatch")
	}
	// the estimate secret opens the commitment on chain, and the price never travels in an argument
	for _, a := range s.Args {
		if a == "1000000" {
			t.Fatal("estimate in the clear")
		}
	}
	edir, _ := p.estimateDir()
	if fi, err := os.Stat(edir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatal(fi, err)
	}
	done := getAs(t, p.handler(), "/done", p.login(t, "lged/pe1")) // other session: nothing to confirm
	_ = done
}

func TestPublishValidatesInput(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	ms := p.ipfs.(*memStore)
	v := publishForm()
	v.Set("title", "")
	v.Set("estimate", "1,000")
	v.Set("periodDays", "x")
	rec := p.act(t, "lged/pe1", "/act/publish", v)
	b := rec.Body.String()
	if rec.Code != 400 {
		t.Fatal(rec.Code)
	}
	for _, f := range []string{"title", "estimate", "periodDays"} {
		if !strings.Contains(b, `href="#f-`+f+`"`) {
			t.Errorf("no summary link for %s", f)
		}
	}
	checkPage(t, b)
	for k, val := range map[string]string{"estimate": "-5", "bidSecurity": "1e9", "minBidders": "0", "periodDays": "6"} {
		v := publishForm()
		v.Set(k, val)
		if rec := p.act(t, "lged/pe1", "/act/publish", v); rec.Code != 400 {
			t.Errorf("%s=%s: %d", k, val, rec.Code)
		}
	}
	if ms.adds != 0 || len(gw.subs) != 0 {
		t.Fatal("validation failures must not touch IPFS or the ledger")
	}
	if m, _ := filepath.Glob(filepath.Join(p.st.root, "shares", "*")); len(m) != 0 {
		t.Fatal("shares dealt for invalid input")
	}
}

func TestPublishRefusedByChaincodeLeavesNoMeta(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	// every PublishTender fails: key them by the generic error map via a wrapper
	p.gw = failingGW{gw, status.Error(codes.Unknown, "LGEDMSP is not a registered procuring entity")}
	rec := p.act(t, "lged/pe1", "/act/publish", publishForm())
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "LGEDMSP is not a registered procuring entity") {
		t.Fatal(rec.Code, rec.Body)
	}
	for _, pat := range []string{"tenders/*", "shares/*"} {
		if m, _ := filepath.Glob(filepath.Join(p.st.root, pat)); len(m) != 0 {
			t.Fatalf("%s left behind: %v", pat, m)
		}
	}
}

// failingGW fails every Submit with err.
type failingGW struct {
	*fakeGW
	err error
}

func (f failingGW) Submit(identity, fn string, args ...string) (r fabric.TxResult, err error) {
	return r, f.err
}

func TestRegisterKeyUsesDealtHash(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id := publishedTender(t, p, gw)
	b, _ := os.ReadFile(filepath.Join(p.st.root, "shares", id, "public.json"))
	pub, _ := opening.ParsePublicKey(b)
	want, _ := opening.KeyHash(pub)
	if rec := p.act(t, "bppa/registrar1", "/act/register-key/"+id, nil); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body)
	}
	last := gw.subs[len(gw.subs)-1]
	if last.Identity != "bppa/registrar1" || last.Fn != "RegisterOpeningKey" || last.Args[0] != id || last.Args[1] != want {
		t.Fatalf("%+v", last)
	}
	if rec := p.act(t, "bppa/registrar1", "/act/register-key/T-unknown", nil); rec.Code != 409 {
		t.Fatalf("unknown tender: %d", rec.Code)
	}
}

func TestAmendKeepsKeyAndUpdatesCID(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id := publishedTender(t, p, gw)
	before, _ := p.readMeta(id)
	var origDoc procure.TenderDocument
	raw, _ := p.ipfs.Cat(before.DocCID)
	_ = json.Unmarshal(raw, &origDoc)
	gw.data["lged/pe1|GetTender|"+id] = `{"tenderID":"` + id + `","closingAt":5000,"status":"PUBLISHED"}`
	// a refused amendment leaves the stored CID alone
	gw.errs[gwKey("lged/pe1", "AmendTender", nil)] = nil
	delete(gw.errs, gwKey("lged/pe1", "AmendTender", nil))
	p.gw = failingFn{gw, "AmendTender", status.Error(codes.Unknown, "tender is closed")}
	if rec := p.act(t, "lged/pe1", "/act/amend/"+id, url.Values{"extendDays": {"1"}, "reason": {"typo"}}); rec.Code != 422 {
		t.Fatal(rec.Code, rec.Body)
	}
	if m, _ := p.readMeta(id); m.DocCID != before.DocCID || m.Amendments != 0 {
		t.Fatal("meta changed after a refused amendment")
	}
	p.gw = gw
	if rec := p.act(t, "lged/pe1", "/act/amend/"+id, url.Values{"extendDays": {"1"}, "reason": {"typo"}}); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body)
	}
	s := gw.subs[len(gw.subs)-1]
	if s.Fn != "AmendTender" || s.Args[0] != id || s.Args[2] != "5020" || s.Args[3] != hashText("typo") {
		t.Fatalf("%+v", s)
	}
	after, _ := p.readMeta(id)
	if after.DocCID == before.DocCID || after.Amendments != 1 {
		t.Fatal("meta not updated", after)
	}
	var doc procure.TenderDocument
	raw, _ = p.ipfs.Cat(after.DocCID)
	_ = json.Unmarshal(raw, &doc)
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != s.Args[1] {
		t.Fatal("new docHash mismatch")
	}
	if doc.OpeningKey.Pub != origDoc.OpeningKey.Pub || len(doc.Attachments) != 1 || !strings.HasPrefix(doc.Attachments[0], "amendment-1: sha256 "+hashText("typo")) {
		t.Fatalf("%+v", doc)
	}
	if rec := p.act(t, "lged/pe1", "/act/amend/T-nope", url.Values{"extendDays": {"1"}, "reason": {"x"}}); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
	if rec := p.act(t, "lged/pe1", "/act/amend/"+id, url.Values{"extendDays": {"-1"}, "reason": {""}}); rec.Code != 400 {
		t.Fatal(rec.Code)
	}
}

// failingFn fails one chaincode function.
type failingFn struct {
	*fakeGW
	fn  string
	err error
}

func (f failingFn) Submit(identity, fn string, args ...string) (fabric.TxResult, error) {
	if fn == f.fn {
		return fabric.TxResult{}, f.err
	}
	return f.fakeGW.Submit(identity, fn, args...)
}

func TestDebarComputesUntil(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	if rec := p.act(t, "bppa/registrar1", "/act/debar", url.Values{"bidderID": {"B002"}, "untilDays": {"30"}, "orderRef": {"ORD-7"}}); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body)
	}
	s := gw.subs[0]
	if s.Fn != "DebarBidder" || s.Args[0] != "B002" || atoiMust(t, s.Args[1]) != p.now().Unix()+30*20 || s.Args[2] != "ORD-7" {
		t.Fatalf("%+v", s)
	}
	for _, v := range []url.Values{{"bidderID": {"B009"}, "untilDays": {"30"}, "orderRef": {"x"}}, {"bidderID": {"B002"}, "untilDays": {"400"}, "orderRef": {"x"}}, {"bidderID": {"B002"}, "untilDays": {"3"}}} {
		if rec := p.act(t, "bppa/registrar1", "/act/debar", v); rec.Code != 400 {
			t.Errorf("%v: %d", v, rec.Code)
		}
	}
}

func TestCloseBeforeTimeShowsChaincodeReason(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	reason := "closingAt not reached yet (plus the 5 s clock-skew grace)"
	p.gw = failingFn{gw, "CloseTender", status.Error(codes.Unknown, reason)}
	rec := p.act(t, "lged/pe1", "/act/close/T1", nil)
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), reason) {
		t.Fatal(rec.Code, rec.Body)
	}
	p.gw = gw
	if rec := p.act(t, "lged/pe1", "/act/close/T1", nil); rec.Code != 303 || gw.subs[0].Fn != "CloseTender" {
		t.Fatal(rec.Code)
	}
	if rec := p.act(t, "lged/pe1", "/act/finalize-award/T1", nil); rec.Code != 303 || gw.subs[1].Fn != "FinalizeAward" {
		t.Fatal(rec.Code)
	}
}

func TestAtoiIn(t *testing.T) {
	for s, want := range map[string]bool{"5": true, "0": true, "365": true, "": false, "-1": false, "1e3": false, "366": false, "1000000": false} {
		if _, got := atoiIn(s, 0, 365); got != want {
			t.Errorf("%q: %v", s, got)
		}
	}
}

func atoiMust(t *testing.T, s string) int64 {
	t.Helper()
	var v int64
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(s, err)
	}
	return v
}
