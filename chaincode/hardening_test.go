package main

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/hyperledger/fabric-chaincode-go/v2/pkg/statebased"
)

// Tests of the B1 hardening batch (see the plan items in the comments).

// 1. on-chain opening quorum: 3 distinct MSPs, at most one PE, one of them BPPA or CAG.
func TestOpeningQuorumNeedsDistinctMSPsAndBPPAOrCAG(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	e.publish("T1", 1)
	e.bid("T1", "B1", 900000)
	e.secure("T1", "B1")
	e.close("T1")
	at := openAt()
	tocAt := func(msp, id string) *fakeCtx { return e.ctx(at, RoleTOCMember, msp, id, "") }
	// three members of one oversight org are one MSP: no opening
	for _, id := range []string{"a", "b", "c"} {
		e.ok(e.cc.ApproveOpening(tocAt(MSPBPPA, id), "T1"))
	}
	if e.tender("T1").Status != StClosed {
		t.Fatal("three approvals from one MSP opened the tender")
	}
	// PE + ACC + BCC are 3 MSPs without BPPA/CAG; BPPA is already there, so use a fresh tender
	e.publish("T2", 1)
	e.bid("T2", "B1", 900000)
	e.secure("T2", "B1")
	e.close("T2")
	e.ok(e.cc.ApproveOpening(tocAt(peMSP, "pe-a"), "T2"))
	e.fail(e.cc.ApproveOpening(tocAt(peMSP, "pe-b"), "T2"), "one opening approval")
	e.ok(e.cc.ApproveOpening(tocAt(MSPACC, "acc"), "T2"))
	e.ok(e.cc.ApproveOpening(tocAt(MSPBCC, "bcc"), "T2"))
	if tn := e.tender("T2"); tn.Status != StClosed || len(tn.OpeningMSPs) != 3 {
		t.Fatalf("PE+ACC+BCC must not open: %+v", tn)
	}
	e.ok(e.cc.ApproveOpening(tocAt(MSPCAG, "cag"), "T2"))
	if e.tender("T2").Status != StOpened {
		t.Fatal("PE+ACC+BCC+CAG should open")
	}
	// ACC and BCC members are accepted as TOC members
	e.fail(e.cc.ApproveOpening(tocAt("OtherMSP", "x"), "T2"), "MSP")
}

// 2. milestone schedule fixed by the TEC chair at FinalizeEvaluation.
func TestMilestoneScheduleValidation(t *testing.T) {
	e := newEnv(t)
	e.toOpened("T1", []int64{900000})
	e.reveal("T1", "B1")
	fin := func(sched []int64) error {
		return e.cc.FinalizeEvaluation(e.tec(openAt()+2), "T1", estimate, e.estSalt(), nil, sched)
	}
	e.fail(fin(nil), "milestoneAmounts")
	e.fail(fin(make([]int64, MaxMilestones+1)), "milestoneAmounts")
	e.fail(fin([]int64{900000, 0}), "milestone amount")
	e.fail(fin([]int64{math.MinInt64}), "milestone amount")
	e.fail(fin([]int64{math.MaxInt64}), "milestone amount")
	e.fail(fin([]int64{500000, 300000}), "winning price")
	e.ok(fin([]int64{500000, 400000}))
	if tn := e.tender("T1"); len(tn.Milestones) != 2 || tn.Milestones[0] != 500000 || tn.Milestones[1] != 400000 {
		t.Fatalf("schedule on the tender view: %v", tn.Milestones)
	}
	if !strings.Contains(e.raw("AWARD", "T1"), `"milestones":[500000,400000]`) {
		t.Fatalf("schedule not stored on the AWARD key: %s", e.raw("AWARD", "T1"))
	}
	if strings.Contains(e.raw("TENDER", "T1"), "500000") {
		t.Fatal("schedule leaked into the TENDER record")
	}
}

func TestRecordPaymentNeedsContractedTender(t *testing.T) {
	e := newEnv(t)
	e.toEvaluated("T1", []int64{900000})
	e.fail(e.cc.RecordPayment(e.ctx(openAt()+9, RoleOracleIBAS, MSPFinance, "f", ""), "T1", 1, "P"), "CONTRACTED")
}

// 3. PE allow-list.
func TestProcuringEntityAllowList(t *testing.T) {
	e := newEnv(t)
	est := EstimateCommitment("T1", estimate, e.estSalt())
	pub := func() error {
		return e.cc.PublishTender(e.pe(t0), "T1", "Title", "OTM", hx("d"), est, secAmt, 1, closingOf(), openingOf())
	}
	e.fail(pub(), "not a registered procuring entity")
	e.fail(e.cc.RegisterProcuringEntity(e.pe(t0), peMSP), "role")
	e.fail(e.cc.RegisterProcuringEntity(e.ctx(t0, RoleRegistrar, peMSP, "r", ""), peMSP), "MSP")
	e.fail(e.cc.RegisterProcuringEntity(e.registrar(t0), ""), "mspID")
	for _, m := range []string{MSPBPPA, MSPCAG, MSPACC, MSPBCC, MSPCivil, MSPBank, MSPFinance} {
		e.fail(e.cc.RegisterProcuringEntity(e.registrar(t0), m), "cannot be a procuring entity")
	}
	e.fail(e.cc.RevokeProcuringEntity(e.registrar(t0), peMSP), "not on the procuring-entity list")
	e.registerPE(peMSP)
	e.registerPE(peMSP) // idempotent
	pol := e.stub.valParams[mustKey(e, objPE, peMSP)]
	ep, err := statebased.NewStateEP(pol)
	if err != nil {
		t.Fatal(err)
	}
	if o := ep.ListOrgs(); len(o) != 2 || !inList(o, MSPBPPA) || !inList(o, MSPCAG) {
		t.Fatalf("PE entry policy orgs %v, want BPPA and CAG", o)
	}
	e.ok(pub())
	e.ok(e.cc.RevokeProcuringEntity(e.registrar(t0), peMSP))
	if e.stub.eventName != EvtProcuringEntityRevoked {
		t.Fatal(e.stub.eventName)
	}
	e.fail(e.cc.PublishTender(e.pe(t0), "T2", "Title", "OTM", hx("d"), EstimateCommitment("T2", estimate, e.estSalt()), secAmt, 1, closingOf(), openingOf()), "not a registered procuring entity")
	if tn := e.tender("T1"); tn.Status != StPublished { // tenders already published are unaffected
		t.Fatal(tn.Status)
	}
	e.registerPE(peMSP)
	e.ok(e.cc.PublishTender(e.pe(t0), "T2", "Title", "OTM", hx("d"), EstimateCommitment("T2", estimate, e.estSalt()), secAmt, 1, closingOf(), openingOf()))
}

func mustKey(e *env, obj string, parts ...string) string {
	k, err := e.stub.CreateCompositeKey(obj, parts)
	if err != nil {
		e.t.Fatal(err)
	}
	return k
}

// 5. integer bounds.
func TestTimeAndAmountBounds(t *testing.T) {
	e := newEnv(t)
	e.registerPE(peMSP)
	est := EstimateCommitment("T1", estimate, e.estSalt())
	pub := func(closing, opening int64) error {
		return e.cc.PublishTender(e.pe(t0), "T1", "Title", "OTM", hx("d"), est, secAmt, 1, closing, opening)
	}
	far := t0 + MaxHorizon + 1
	e.fail(pub(math.MinInt64, closingOf()), "closingAt")
	e.fail(pub(math.MaxInt64, math.MaxInt64), "closingAt")
	e.fail(pub(far, far), "closingAt")
	e.fail(pub(closingOf(), math.MinInt64), "openingAt")
	e.fail(pub(closingOf(), math.MaxInt64), "openingAt")
	e.register("B1")
	e.publish("T2", 1)
	e.bid("T2", "B1", 900000)
	for _, v := range []int64{math.MinInt64, math.MaxInt64, 0, -1} {
		e.fail(e.cc.AmendTender(e.pe(t0+day), "T2", hx("d2"), v, hx("why")), "newClosingAt")
		e.fail(e.cc.RecordBidSecurity(e.bank(t0+day), "T2", "B1", "BG", v, closingOf()+120*day), "amount")
	}
	for _, v := range []int64{math.MinInt64, math.MaxInt64, 0} {
		e.fail(e.cc.RecordBidSecurity(e.bank(t0+day), "T2", "B1", "BG", secAmt, v), "validUntil")
		e.fail(e.cc.DebarBidder(e.registrar(t0), "B1", v, "ORD"), "until")
	}
	// shifting openingAt past the horizon is refused too
	e.ok(e.cc.AmendTender(e.pe(t0+day), "T2", hx("d2"), closingOf()+1, hx("why"))) // fine
	e.fail(e.cc.AmendTender(e.pe(t0+day), "T2", hx("d3"), t0+day+MaxHorizon, hx("why")), "10 years")
	// performance security amount
	e = newEnv(t)
	e.toEvaluated("T3", []int64{900000})
	e.ok(e.cc.ApproveAward(e.hope(openAt()+2), "T3"))
	end := e.standstillEnd("T3") + SkewGrace
	e.ok(e.cc.FinalizeAward(e.anyone(end), "T3"))
	for _, v := range []int64{math.MinInt64, math.MaxInt64, 0} {
		e.fail(e.cc.RecordPerformanceSecurity(e.bank(end), "T3", "PS", v), "amount")
	}
}

// 6. clock-skew grace on state-advancing calls.
func TestSkewGraceOnStateAdvancingCalls(t *testing.T) {
	e := newEnv(t)
	e.register("B1", "B2")
	e.publish("T1", 1)
	e.bid("T1", "B1", 900000)
	e.secure("T1", "B1")
	e.fail(e.cc.CloseTender(e.anyone(closingOf()), "T1"), "closingAt")
	e.fail(e.cc.CloseTender(e.anyone(closeAt()-1), "T1"), "closingAt")
	e.ok(e.cc.CloseTender(e.anyone(closeAt()), "T1"))
	e.fail(e.cc.ApproveOpening(e.toc(openingOf(), 1), "T1"), "openingAt")
	e.fail(e.cc.ApproveOpening(e.toc(openAt()-1, 1), "T1"), "openingAt")
	e.open("T1")
	// an unrevealed second bid keeps the reveal window; its end gets the grace as well
	e.fail(e.cc.FinalizeEvaluation(e.tec(openingOf()+RevealWindow+SkewGrace-1), "T1", estimate, e.estSalt(), nil, []int64{1}), "reveal window")
}

func TestSkewGraceOnAwardAndLapse(t *testing.T) {
	e := newEnv(t)
	e.toEvaluated("T1", []int64{900000})
	e.ok(e.cc.ApproveAward(e.hope(openAt()+2), "T1"))
	end := e.standstillEnd("T1")
	e.fail(e.cc.FinalizeAward(e.anyone(end), "T1"), "standstill")
	e.fail(e.cc.FinalizeAward(e.anyone(end+SkewGrace-1), "T1"), "standstill")
	e.ok(e.cc.FinalizeAward(e.anyone(end+SkewGrace), "T1"))
}

// 7. liveness: ExpireTender and FlagComplaintOverdue.
func TestExpireTender(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	e.publish("T1", 1)
	stuck := openingOf() + TenderExpiry + SkewGrace
	e.fail(e.cc.ExpireTender(e.anyone(stuck-1), "T1"), "not stuck")
	e.ok(e.cc.ExpireTender(e.anyone(stuck), "T1"))
	if e.stub.eventName != EvtTenderExpired {
		t.Fatal(e.stub.eventName)
	}
	if tn := e.tender("T1"); tn.Status != StFailed {
		t.Fatalf("status %s", tn.Status)
	}
	if !e.hasFlag("T1", FlagTenderExpired) {
		t.Fatal("TENDER_EXPIRED flag missing")
	}
	// the TENDER and AWARD keys are untouched: no PE endorsement is needed for the expiry
	if strings.Contains(e.raw("TENDER", "T1"), "FAILED") || strings.Contains(e.raw("AWARD", "T1"), "FAILED") {
		t.Fatal("expiry wrote the policy-protected keys")
	}
	e.fail(e.cc.ExpireTender(e.anyone(stuck+1), "T1"), "FAILED")
	e.fail(e.cc.CloseTender(e.anyone(stuck+1), "T1"), "FAILED")

	// OPENED but never evaluated
	e = newEnv(t)
	e.toOpened("T2", []int64{900000})
	e.ok(e.cc.ExpireTender(e.anyone(stuck), "T2"))
	e.fail(e.evaluate("T2", nil), "FAILED")

	// an evaluated tender cannot be expired (the later stages have their own rules)
	e = newEnv(t)
	e.toEvaluated("T3", []int64{900000})
	e.fail(e.cc.ExpireTender(e.anyone(stuck), "T3"), "EVALUATED")
	e.fail(e.cc.ExpireTender(e.anyone(stuck), "NOPE"), "not found")
}

func TestFlagComplaintOverdue(t *testing.T) {
	e := newEnv(t)
	e.toEvaluated("T1", []int64{900000, 950000})
	evalT := openAt() + 2
	e.ok(e.cc.ApproveAward(e.hope(evalT), "T1"))
	e.ok(e.cc.FileComplaint(e.bidder(evalT+1, "B2"), "T1", "C1", hx("g")))
	due := evalT + 1 + ComplaintDeadline + SkewGrace
	e.fail(e.cc.FlagComplaintOverdue(e.anyone(due-1), "T1", "C1"), "not overdue")
	e.fail(e.cc.FlagComplaintOverdue(e.anyone(due), "T1", "NOPE"), "not found")
	e.ok(e.cc.FlagComplaintOverdue(e.anyone(due), "T1", "C1"))
	if !e.hasFlag("T1", FlagComplaintOverdue) {
		t.Fatal("COMPLAINT_OVERDUE missing")
	}
	// the flag does not decide anything: the complaint stays OPEN and the tender UNDER_REVIEW
	if tn := e.tender("T1"); tn.Status != StUnderReview || tn.OpenComplaints != 1 {
		t.Fatalf("%+v", tn)
	}
	if err := e.cc.FlagComplaintOverdue(e.anyone(due+5), "T1", "C1"); err != nil || e.stub.events != 0 {
		t.Fatalf("idempotent second call: %v, %d events", err, e.stub.events)
	}
	e.ok(e.cc.ResolveComplaint(e.panel(due), "T1", "C1", DecisionDismissed, hx("d")))
	e.fail(e.cc.FlagComplaintOverdue(e.anyone(due), "T1", "C1"), "OPEN required")
}

// 8. bid reads are confidential until the tender is opened.
func TestBidReadsConfidentialBeforeOpening(t *testing.T) {
	e := newEnv(t)
	e.register("B1", "B2")
	e.publish("T1", 1)
	e.bid("T1", "B1", 900000)
	e.bid("T1", "B2", 800000)
	public := func() *fakeCtx { return e.ctx(t0, RoleBidder, MSPBPPA, "id-B3", "B3") }
	e.fail2(e.cc.GetBid(e.anyone(t0), "T1", "B1"))
	e.fail2(e.cc.GetBid(public(), "T1", "B1"))
	e.fail2(e.cc.GetBid(e.ctx(t0, RolePEOfficial, peMSP, "pe1", ""), "T1", "B1"))
	e.fail2(e.cc.GetBid(e.tec(t0), "T1", "B1"))                                     // PE roles never see identities early
	e.fail2(e.cc.GetBid(e.ctx(t0, RoleTOCMember, peMSP, "toc-pe", ""), "T1", "B1")) // not even the PE's own TOC members
	if b, err := e.cc.GetBid(e.bidder(t0, "B1"), "T1", "B1"); err != nil || b.BidderID != "B1" {
		t.Fatalf("a bidder must read its own bid: %v", err)
	}
	for name, ctx := range map[string]*fakeCtx{
		"toc": e.toc(t0, 1), "panel": e.panel(t0), "bank": e.bank(t0),
		"cag": e.ctx(t0, "", MSPCAG, "auditor", ""), "acc": e.ctx(t0, "", MSPACC, "auditor", ""),
	} {
		if b, err := e.cc.GetBid(ctx, "T1", "B1"); err != nil || b.BidderID != "B1" {
			t.Fatalf("%s must read bids: %v", name, err)
		}
	}
	// ListBids for everyone else: counts only, no identities, no package CIDs
	got, err := e.cc.ListBids(e.anyone(t0), "T1")
	e.okQ(err)
	if len(got) != 2 {
		t.Fatalf("redacted list has %d entries, want the count 2", len(got))
	}
	raw, _ := json.Marshal(got)
	for _, leak := range []string{"B1", "B2", "cid-B1", "id-B1"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("redacted list leaks %q: %s", leak, raw)
		}
	}
	if full, err := e.cc.ListBids(e.panel(t0), "T1"); err != nil || len(full) != 2 || full[0].BidderID != "B1" {
		t.Fatalf("privileged list: %v %v", full, err)
	}
	// everyone after OPENED
	e.secure("T1", "B1")
	e.close("T1")
	e.fail2(e.cc.GetBid(e.anyone(closeAt()), "T1", "B1"))
	e.open("T1")
	if b, err := e.cc.GetBid(e.anyone(openAt()), "T1", "B1"); err != nil || b.BidderID != "B1" {
		t.Fatalf("after OPENED anyone reads: %v", err)
	}
	if full, err := e.cc.ListBids(e.anyone(openAt()), "T1"); err != nil || full[0].BidderID != "B1" {
		t.Fatalf("after OPENED anyone lists: %v", err)
	}
}

func (e *env) fail2(_ *Bid, err error) {
	e.t.Helper()
	e.fail(err, "confidential")
}

// 9. lows.
func TestDuplicateCommitmentRejected(t *testing.T) {
	e := newEnv(t)
	e.register("B1", "B2")
	e.publish("T1", 1)
	e.bid("T1", "B1", 900000)
	c := BidCommitment("T1", "B1", 900000, e.salts["T1B1"])
	e.fail(e.cc.SubmitBid(e.bidder(t0+day, "B2"), "T1", c, "cid-copy"), "already used")
	// the owner may replace its own bid, also with the same commitment
	e.ok(e.cc.SubmitBid(e.bidder(t0+day, "B1"), "T1", c, "cid-B1b"))
}

// SubmitBid must not range-scan the tender's bids: on a real peer any bid committed meanwhile turns the scan
// into a PHANTOM_READ_CONFLICT, so concurrent bidders on one tender would fail (the load benchmark showed most of them failing).
func TestSubmitBidReadsNoRange(t *testing.T) {
	e := newEnv(t)
	e.register("B1", "B2")
	e.publish("T1", 1)
	e.bid("T1", "B1", 900000)
	e.stub.ranges = nil
	e.bid("T1", "B2", 800000)
	if len(e.stub.ranges) != 0 {
		t.Fatalf("SubmitBid ran range queries over %v", e.stub.ranges)
	}
}

// The commitment index follows replacement and withdrawal: a freed commitment can be used again by another bidder,
// a withdrawn bid's commitment cannot (as before: withdrawn bids still count).
func TestCommitmentIndexFollowsReplacement(t *testing.T) {
	e := newEnv(t)
	e.register("B1", "B2")
	e.publish("T1", 1)
	e.bid("T1", "B1", 900000)
	old := BidCommitment("T1", "B1", 900000, e.salts["T1B1"])
	e.ok(e.cc.SubmitBid(e.bidder(t0+day, "B1"), "T1", hx("new-b1"), "cid-B1b"))
	e.ok(e.cc.SubmitBid(e.bidder(t0+day, "B2"), "T1", old, "cid-B2")) // B1 no longer uses it
	e.fail(e.cc.SubmitBid(e.bidder(t0+day, "B1"), "T1", old, "cid-B1c"), "already used")
}

func TestLateAmendmentFlagKeepsEachVersion(t *testing.T) {
	e := newEnv(t)
	e.publish("T1", 1)
	late := closingOf() - 3*day
	e.ok(e.cc.AmendTender(e.pe(late), "T1", hx("d2"), late+7*day, hx("why")))
	late2 := late + 7*day - 3*day
	e.ok(e.cc.AmendTender(e.pe(late2), "T1", hx("d3"), late2+7*day, hx("why")))
	n := 0
	for _, f := range e.flags("T1") {
		if strings.HasPrefix(f, FlagLateAmendment+":T1@v") {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("want one LATE_AMENDMENT flag per amendment version, got %v", e.flags("T1"))
	}
}

func TestRevealWindowCloses(t *testing.T) {
	e := newEnv(t)
	e.toOpened("T1", []int64{900000, 800000})
	end := openingOf() + RevealWindow
	late := func(ts int64) error {
		_, err := e.cc.RevealBid(e.bidder(ts, "B1"), "T1", "B1", e.prices["T1B1"], e.salts["T1B1"])
		return err
	}
	e.fail(late(end), "reveal window closed")
	_, err := e.cc.RevealBid(e.toc(end, 1), "T1", "B1", e.prices["T1B1"], e.salts["T1B1"])
	e.fail(err, "reveal window closed")
	_, err = e.cc.RevealBid(e.bidder(end-1, "B1"), "T1", "B1", e.prices["T1B1"], e.salts["T1B1"])
	e.okQ(err)
	// after the window FinalizeEvaluation marks the unrevealed bid NOT_REVEALED
	e.ok(e.fe(e.tec(end+SkewGrace), "T1", estimate, e.estSalt(), nil))
	if !e.hasFlag("T1", FlagNotRevealed) {
		t.Fatal("NOT_REVEALED missing")
	}
}

func TestSchemaVersionStoredAndChecked(t *testing.T) {
	e := newEnv(t)
	e.publish("T1", 1)
	for _, k := range []string{"TENDER", "AWARD", "PROCURINGENTITY", "OPENINGKEY"} {
		parts := []string{"T1"}
		if k == "PROCURINGENTITY" {
			parts = []string{peMSP}
		}
		if !strings.Contains(e.raw(k, parts...), `"schemaVersion":1`) {
			t.Fatalf("%s record has no schemaVersion: %s", k, e.raw(k, parts...))
		}
	}
	// a record written by a newer schema is refused, never half-read
	e.stub.state[mustKey(e, "TENDER", "T1")] = []byte(`{"tenderID":"T1","schemaVersion":2}`)
	_, err := e.cc.GetTender(e.anyone(t0), "T1")
	e.fail(err, "schemaVersion 2")
	// ... also through range scans
	e.stub.state[mustKey(e, "FLAG", "T1", "X", "y")] = []byte(`{"schemaVersion":9}`)
	_, err = e.cc.ListFlags(e.anyone(t0), "T1")
	e.fail(err, "schemaVersion 9")
	// a legacy record without the field still reads
	e.stub.state[mustKey(e, "TENDER", "T1")] = []byte(`{"tenderID":"T1","status":"PUBLISHED"}`)
	if _, err := e.cc.GetTender(e.anyone(t0), "T1"); err != nil {
		t.Fatal(err)
	}
}

func TestCertificateFingerprintEnforced(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	e.publish("T1", 1)
	c := BidCommitment("T1", "B1", 5, hx("s"))
	stolen := e.bidder(t0+day, "B1")
	stolen.id.certRaw = "another-certificate"
	e.fail(e.cc.SubmitBid(stolen, "T1", c, "cid"), "fingerprint")
	e.bid("T1", "B1", 900000)
	e.secure("T1", "B1")
	e.close("T1")
	e.open("T1")
	stolen = e.bidder(openAt()+1, "B1")
	stolen.id.certRaw = "another-certificate"
	_, err := e.cc.RevealBid(stolen, "T1", "B1", e.prices["T1B1"], e.salts["T1B1"])
	e.fail(err, "fingerprint")
	e.reveal("T1", "B1") // the registered certificate works
}

func TestUpdateBidderCert(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	e.publish("T1", 1)
	c := BidCommitment("T1", "B1", 5, hx("s"))
	re := func(ts int64) *fakeCtx { x := e.bidder(ts, "B1"); x.id.certRaw = "re-enrolled"; return x }
	e.fail(e.cc.SubmitBid(re(t0+day), "T1", c, "cid"), "fingerprint")
	why := hx("reenroll")
	e.fail(e.cc.UpdateBidderCert(e.pe(t0), "B1", hx("re-enrolled"), why), "role")
	e.fail(e.cc.UpdateBidderCert(e.ctx(t0, RoleRegistrar, peMSP, "r", ""), "B1", hx("re-enrolled"), why), "MSP")
	e.fail(e.cc.UpdateBidderCert(e.registrar(t0), "B1", "short", why), "newCertFingerprint")
	e.fail(e.cc.UpdateBidderCert(e.registrar(t0), "B1", hx("re-enrolled"), "bad"), "reasonHash")
	e.fail(e.cc.UpdateBidderCert(e.registrar(t0), "B9", hx("re-enrolled"), why), "not registered")
	e.ok(e.cc.UpdateBidderCert(e.registrar(t0+1), "B1", hx("re-enrolled"), why))
	if e.stub.eventName != EvtBidderCertUpdated {
		t.Fatal(e.stub.eventName)
	}
	e.ok(e.cc.SubmitBid(re(t0+day), "T1", c, "cid"))
	e.fail(e.cc.SubmitBid(e.bidder(t0+day, "B1"), "T1", c, "cid"), "fingerprint")
	b, err := loadBidder(e.stub, "B1")
	if err != nil || len(b.CertHistory) != 1 || b.CertHistory[0].OldFingerprint != hx("cert-B1") || b.CertHistory[0].At != t0+1 || b.CertHistory[0].By != "reg1" || b.CertHistory[0].ReasonHash != why {
		t.Fatalf("history %+v %v", b, err)
	}
}

// D2: events emitted before OPENED carry no bidder identity.
func TestEarlyEventsDoNotNameTheBidder(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	e.publish("T1", 1)
	e.bid("T1", "B1", 900000)
	if strings.Contains(string(e.stub.eventData), "B1") {
		t.Fatalf("BidCommitted names the bidder: %s", e.stub.eventData)
	}
	e.secure("T1", "B1")
	if strings.Contains(string(e.stub.eventData), "B1") {
		t.Fatalf("BidSecurityRecorded names the bidder: %s", e.stub.eventData)
	}
	e.ok(e.cc.WithdrawBid(e.bidder(t0+day, "B1"), "T1"))
	if strings.Contains(string(e.stub.eventData), "B1") {
		t.Fatalf("BidWithdrawn names the bidder: %s", e.stub.eventData)
	}
}

// every bidder entry point checks the certificate
func TestAllBidderPathsCheckCertificate(t *testing.T) {
	e := newEnv(t)
	e.toEvaluated("T1", []int64{900000})
	e.ok(e.cc.ApproveAward(e.hope(openAt()+2), "T1"))
	bad := func(ts int64) *fakeCtx { x := e.bidder(ts, "B1"); x.id.certRaw = "stolen"; return x }
	e.fail(e.cc.FileComplaint(bad(openAt()+3), "T1", "C1", hx("g")), "fingerprint")
	e.fail(e.cc.WithdrawBid(bad(t0+day), "T1"), "fingerprint")
	e.ok(e.cc.FileComplaint(e.bidder(openAt()+3, "B1"), "T1", "C1", hx("g")))
}

// UpdateBidderCert takeover protections.
func TestUpdateBidderCertGuards(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	why := hx("why")
	key := mustKey(e, objBidder, "B1")
	ep, err := statebased.NewStateEP(e.stub.valParams[key])
	if err != nil || len(ep.ListOrgs()) != 2 || !inList(ep.ListOrgs(), MSPBPPA) || !inList(ep.ListOrgs(), MSPCAG) {
		t.Fatalf("BIDDER key policy: %v %v", ep, err)
	}
	e.fail(e.cc.UpdateBidderCert(e.registrar(t0), "B1", hx("cert-B1"), why), "current")
	e.publish("T1", 1)
	e.bid("T1", "B1", 900000)
	e.fail(e.cc.UpdateBidderCert(e.registrar(t0), "B1", hx("new"), why), "COMMITTED")
	e.ok(e.cc.WithdrawBid(e.bidder(t0+day, "B1"), "T1"))
	e.ok(e.cc.UpdateBidderCert(e.registrar(t0+day), "B1", hx("new"), why))
	delete(e.stub.valParams, key)
	e.ok(e.cc.UpdateBidderCert(e.registrar(t0+day), "B1", hx("newer"), why))
	if _, ok := e.stub.valParams[key]; !ok {
		t.Fatal("policy not (re)set on update")
	}
}

func TestRegisterBidderFingerprintMustBeHex64(t *testing.T) {
	e := newEnv(t)
	e.fail(e.cc.RegisterBidder(e.registrar(t0), "B1", hx("r"), "not-hex"), "certFingerprint")
}

// ExpireTender must not kill a re-evaluation after an upheld complaint.
func TestExpireTenderSparesReevaluation(t *testing.T) {
	e := newEnv(t)
	e.toEvaluated("T1", []int64{900000, 950000})
	evalT := openAt() + 2
	e.ok(e.cc.ApproveAward(e.hope(evalT), "T1"))
	e.ok(e.cc.FileComplaint(e.bidder(evalT+1, "B1"), "T1", "C1", hx("g")))
	upheldAt := openingOf() + TenderExpiry + SkewGrace + 10
	e.ok(e.cc.ResolveComplaint(e.panel(upheldAt), "T1", "C1", DecisionUpheld, hx("d")))
	e.fail(e.cc.ExpireTender(e.anyone(upheldAt+1), "T1"), "not stuck")
	e.ok(e.cc.ExpireTender(e.anyone(upheldAt+TenderExpiry+SkewGrace), "T1"))
}

// a tender expired before it was opened keeps its bidders confidential
func TestExpiredUnopenedTenderStaysRedacted(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	e.publish("T1", 1)
	e.bid("T1", "B1", 900000)
	e.ok(e.cc.ExpireTender(e.anyone(openingOf()+TenderExpiry+SkewGrace), "T1"))
	e.fail2(e.cc.GetBid(e.anyone(t0), "T1", "B1"))
	l, err := e.cc.ListBids(e.anyone(t0), "T1")
	e.okQ(err)
	if len(l) != 1 || l[0].BidderID != "" {
		t.Fatalf("%+v", l)
	}
}

// a failed evaluation needs no milestone schedule
func TestFailedEvaluationNeedsNoSchedule(t *testing.T) {
	e := newEnv(t)
	e.toOpened("T1", []int64{900000}) // B1 never reveals
	e.ok(e.cc.FinalizeEvaluation(e.tec(openingOf()+RevealWindow+SkewGrace), "T1", estimate, e.estSalt(), nil, nil))
	if e.tender("T1").Status != StFailed {
		t.Fatal("not failed")
	}
}
