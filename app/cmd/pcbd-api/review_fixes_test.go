package main

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"pcbd/internal/fabric"
	"pcbd/internal/sealed"
)

func contractedTender(p *portal, gw *fakeGW, readers ...string) {
	p.api.track("TenderPublished", []byte(`{"tenderID":"T1"}`), strings.Repeat("e", 64), 3)
	for _, r := range readers {
		gw.data[r+"|GetTender|T1"] = `{"tenderID":"T1","title":"Road","status":"CONTRACTED","milestones":[500,400]}`
	}
}

func TestMilestoneTasksOfferedBeforeFirstApproval(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	contractedTender(p, gw, "lged/eng1")
	// GetMilestone answers "not found" until the first approval creates the record
	b := getAs(t, p.handler(), "/inbox", p.login(t, "lged/eng1")).Body.String()
	if !strings.Contains(b, "Approve milestone 1") || !strings.Contains(b, "Approve milestone 2") {
		t.Fatal(b)
	}
	gw.data["lged/eng1|GetMilestone|T1|1"] = `{"status":"PENDING","approvalRoles":["ENGINEER"]}`
	b = getAs(t, p.handler(), "/inbox", p.login(t, "lged/eng1")).Body.String()
	if strings.Contains(b, "Approve milestone 1") || !strings.Contains(b, "Approve milestone 2") {
		t.Fatal("own approval must remove the task", b)
	}
}

func TestMilestoneSecondApproverUsesFirstEvidence(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	if rec := p.act(t, "lged/eng1", "/act/milestone/T1/1", url.Values{"evidence": {"site visit"}}); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body)
	}
	form := getAs(t, p.handler(), "/act/milestone/T1/1", p.login(t, "civil/monitor1")).Body.String()
	if !strings.Contains(form, "site visit") || strings.Contains(form, `id="f-evidence"`) {
		t.Fatal("the second approver must see the first approver's evidence, read-only:", form)
	}
	if rec := p.act(t, "civil/monitor1", "/act/milestone/T1/1", nil); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body)
	}
	if a, b := gw.subs[0].Args[2], gw.subs[1].Args[2]; a != b || a != hashText("site visit") {
		t.Fatalf("evidence hashes differ: %s %s", a, b)
	}
	// milestone 2 is independent
	if rec := p.act(t, "civil/monitor1", "/act/milestone/T1/2", url.Values{"evidence": {"other"}}); rec.Code != 303 || gw.subs[2].Args[2] != hashText("other") {
		t.Fatal(rec.Code)
	}
}

func TestBidRetryAfterUnknownOutcomeChecksChainFirst(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id, _ := openTender(t, p, gw, "bppa/bidder1")
	// the gateway fails after ordering: outcome unknown, salt stays
	p.gw = failingFn{gw, "SubmitBid", status.Error(codes.Aborted, "failed to submit transaction to orderer")}
	if rec := p.act(t, "bppa/bidder1", "/act/bid/"+id, url.Values{"price": {"900000"}}); rec.Code != 422 && rec.Code != 503 {
		t.Fatal(rec.Code)
	}
	dir, _ := p.secretDir("bppa-bidder1")
	if ok, _ := sealed.SecretExists(dir, id, "B001"); !ok {
		t.Fatal("an Aborted submit is not proof that the bid is not on chain; the salt must stay")
	}
	// retry while the chain still has no bid: the stored commitment is submitted again, no second salt
	before, _ := os.ReadFile(secretFile(dir, id, "B001"))
	p.gw = gw
	if rec := p.act(t, "bppa/bidder1", "/act/bid/"+id, url.Values{"price": {"900000"}}); rec.Code != 303 {
		t.Fatalf("retry: %d %s", rec.Code, rec.Body)
	}
	after, _ := os.ReadFile(secretFile(dir, id, "B001"))
	s := submitsOf(gw, "SubmitBid")
	if string(before) != string(after) || len(s) != 1 {
		t.Fatal("retry must reuse the stored secret", len(s))
	}
	// now the chain has the bid: a third POST is a double submit
	if rec := p.act(t, "bppa/bidder1", "/act/bid/"+id, url.Values{"price": {"900000"}}); rec.Code != 409 || len(submitsOf(gw, "SubmitBid")) != 1 {
		t.Fatal(rec.Code)
	}
	// a ledger outage during the check is an outage, never a second bid
	id2, _ := openTender(t, p, gw, "bppa/bidder1")
	p.gw = failingFn{gw, "SubmitBid", status.Error(codes.Unavailable, "dial tcp")}
	p.act(t, "bppa/bidder1", "/act/bid/"+id2, url.Values{"price": {"5"}})
	gw.errs["bppa/bidder1|GetBid|"+id2+"|B001"] = status.Error(codes.Unavailable, "dial tcp 10.1.1.1:7051")
	p.gw = gw
	if rec := p.act(t, "bppa/bidder1", "/act/bid/"+id2, url.Values{"price": {"5"}}); rec.Code != 503 || strings.Contains(rec.Body.String(), "10.1.1.1") {
		t.Fatal(rec.Code)
	}
}

func TestPublishKeepsSharesWhenOutcomeUnknown(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	p.gw = failingFn{gw, "PublishTender", status.Error(codes.Aborted, "failed to submit transaction to orderer: dial 10.1.1.1")}
	rec := p.act(t, "lged/pe1", "/act/publish", publishForm())
	if rec.Code != 422 && rec.Code != 503 {
		t.Fatal(rec.Code)
	}
	if m, _ := filepath.Glob(filepath.Join(p.st.root, "shares", "*", "public.json")); len(m) != 1 {
		t.Fatal("shares must survive an unknown publish outcome", m)
	}
	if m, _ := filepath.Glob(filepath.Join(p.st.root, "tenders", "*.json")); len(m) != 1 {
		t.Fatal("tender meta must survive an unknown publish outcome", m)
	}
}

func TestLedgerOutageIs503NotEmptyInbox(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	p.api.track("TenderPublished", []byte(`{"tenderID":"T1"}`), "x", 1)
	gw.errs["lged/pe1|GetTender|T1"] = status.Error(codes.Unavailable, "dial tcp 10.1.1.1:7051: refused")
	for _, path := range []string{"/inbox", "/tenders/T1"} {
		rec := getAs(t, p.handler(), path, p.login(t, "lged/pe1"))
		if rec.Code != 503 || strings.Contains(rec.Body.String(), "10.1.1.1") || !strings.Contains(rec.Body.String(), "Nothing was recorded") {
			t.Errorf("%s: %d", path, rec.Code)
		}
		checkPage(t, rec.Body.String())
	}
	// a refusal is still just "nothing to show"
	delete(gw.errs, "lged/pe1|GetTender|T1")
	if rec := getAs(t, p.handler(), "/inbox", p.login(t, "lged/pe1")); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
}

type slowGW struct {
	*fakeGW
	d time.Duration
}

func (s slowGW) Evaluate(identity, fn string, args ...string) ([]byte, error) {
	time.Sleep(s.d)
	return s.fakeGW.Evaluate(identity, fn, args...)
}

func TestInboxDeadlineBoundsSlowPeers(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	for _, id := range []string{"T1", "T2", "T3", "T4", "T5", "T6"} {
		p.api.track("TenderPublished", []byte(`{"tenderID":"`+id+`"}`), id, 1)
	}
	p.gw = slowGW{gw, 400 * time.Millisecond}
	old := inboxDeadline
	inboxDeadline = 100 * time.Millisecond
	defer func() { inboxDeadline = old }()
	start := time.Now()
	rec := getAs(t, p.handler(), "/inbox", p.login(t, "lged/pe1"))
	if rec.Code != 503 || time.Since(start) > 350*time.Millisecond {
		t.Fatal(rec.Code, time.Since(start))
	}
}

// failOnce fails the nth submit of fn.
type failNth struct {
	*fakeGW
	fn  string
	n   int
	err error
	mu  sync.Mutex
	cnt int
}

func (f *failNth) Submit(identity, fn string, args ...string) (fabric.TxResult, error) {
	f.mu.Lock()
	if fn == f.fn {
		f.cnt++
		if f.cnt == f.n {
			f.mu.Unlock()
			return fabric.TxResult{}, f.err
		}
	}
	f.mu.Unlock()
	return f.fakeGW.Submit(identity, fn, args...)
}

func TestShareFailureStillListsCommittedReveals(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id, _ := openedTender(t, p, gw)
	p.act(t, "lged/toc1", "/act/share/"+id, nil)
	p.act(t, "acc/toc-acc", "/act/share/"+id, nil)
	p.gw = &failNth{fakeGW: gw, fn: "RevealBid", n: 2, err: status.Error(codes.Unavailable, "dial tcp")}
	rec := p.act(t, "bcc/toc-bcc", "/act/share/"+id, nil)
	b := rec.Body.String()
	if rec.Code != 503 || !strings.Contains(b, "Already recorded before the problem: RevealBid B003") || !strings.Contains(b, strings.Repeat("0", 63)) {
		t.Fatal(rec.Code, b)
	}
}

func TestSimulateIsForTheProcuringEntityOnly(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id, _ := openTender(t, p, gw, "bppa/bidder1")
	for _, who := range []string{"bppa/bidder1", "cag/auditor1", "lged/tec1", "bb/bank1"} {
		if rec := p.act(t, who, "/act/simulate/"+id, nil); rec.Code != 403 {
			t.Errorf("%s: %d", who, rec.Code)
		}
	}
	if len(submitsOf(gw, "SubmitBid")) != 0 {
		t.Fatal("simulated bids added by a non-PE role")
	}
}

func TestClassifyHidesGatewayTextOfUnknownAndNotFound(t *testing.T) {
	for _, c := range []codes.Code{codes.Unknown, codes.NotFound} {
		m, k := classify(status.Error(c, "rpc error: peer0.bppa.pcbd.bd:7051 transport closing"))
		if k != errChaincode || strings.Contains(m, "7051") || m != "The ledger refused the request." {
			t.Errorf("%v: %q", c, m)
		}
	}
	if m, k := classify(ccErr("tender is closed")); k != errChaincode || !strings.Contains(m, "tender is closed") {
		t.Fatal(m)
	}
	if notCommitted(status.Error(codes.Aborted, "orderer")) || !notCommitted(ccErr("x")) || notCommitted(status.Error(codes.Unavailable, "x")) {
		t.Fatal("notCommitted")
	}
}
