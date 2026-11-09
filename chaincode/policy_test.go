package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/hyperledger/fabric-protos-go-apiv2/common"
	"github.com/hyperledger/fabric-protos-go-apiv2/msp"
	"google.golang.org/protobuf/proto"
)

// policyEnvelope decodes the key-level policy stored for a composite key.
func (e *env) policyEnvelope(objType string, keyParts ...string) *common.SignaturePolicyEnvelope {
	e.t.Helper()
	key, _ := e.stub.CreateCompositeKey(objType, keyParts)
	raw, ok := e.stub.valParams[key]
	if !ok {
		e.t.Fatalf("no key-level policy on %s", objType)
	}
	spe := &common.SignaturePolicyEnvelope{}
	if err := proto.Unmarshal(raw, spe); err != nil {
		e.t.Fatal(err)
	}
	return spe
}

// raw returns the committed bytes under a composite key ("" when absent).
func (e *env) raw(objType string, keyParts ...string) string {
	key, _ := e.stub.CreateCompositeKey(objType, keyParts)
	return string(e.stub.state[key])
}

// satisfied evaluates a signature policy against a set of signing orgs (each signing as a peer).
// It is a hand evaluator with the same semantics as Fabric's cauthdsl for these policies (NOutOf over
// SignedBy role principals; every principal here is a distinct org, so one signature never counts twice).
// Fabric's real evaluator lives in the full hyperledger/fabric module, which would add hundreds of
// transitive dependencies to a chaincode module, so it is not imported.
func satisfied(t *testing.T, spe *common.SignaturePolicyEnvelope, rule *common.SignaturePolicy, signers map[string]bool) bool {
	t.Helper()
	switch r := rule.Type.(type) {
	case *common.SignaturePolicy_SignedBy:
		pr := spe.Identities[r.SignedBy]
		if pr.PrincipalClassification != msp.MSPPrincipal_ROLE {
			t.Fatal("principal is not a role")
		}
		role := &msp.MSPRole{}
		if err := proto.Unmarshal(pr.Principal, role); err != nil {
			t.Fatal(err)
		}
		if role.Role != msp.MSPRole_PEER {
			t.Fatalf("role %v, want PEER", role.Role)
		}
		return signers[role.MspIdentifier]
	case *common.SignaturePolicy_NOutOf_:
		n := 0
		for _, sub := range r.NOutOf.Rules {
			if satisfied(t, spe, sub, signers) {
				n++
			}
		}
		return n >= int(r.NOutOf.N)
	}
	t.Fatal("unknown rule type")
	return false
}

func orgs(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

func TestAwardKeyPolicyIsPEAndBPPAAndCAGOrACC(t *testing.T) {
	e := newEnv(t)
	e.toOpened("T1", []int64{900000, 950000})
	// the AWARD key and its strict policy exist from publication, before any award step
	spe := e.policyEnvelope("AWARD", "T1")
	// structure: 3-of-3 over [PE, BPPA, 1-of-2(CAG, ACC)]
	top := spe.Rule.GetNOutOf()
	if top == nil || top.N != 3 || len(top.Rules) != 3 {
		t.Fatalf("top rule %v", spe.Rule)
	}
	inner := top.Rules[2].GetNOutOf()
	if inner == nil || inner.N != 1 || len(inner.Rules) != 2 {
		t.Fatalf("inner rule %v", top.Rules[2])
	}
	cases := []struct {
		name    string
		signers map[string]bool
		want    bool
	}{
		{"PE+BPPA+CAG", orgs(peMSP, MSPBPPA, MSPCAG), true},
		{"PE+BPPA+ACC", orgs(peMSP, MSPBPPA, MSPACC), true},
		{"PE+BPPA+CAG+ACC", orgs(peMSP, MSPBPPA, MSPCAG, MSPACC), true},
		{"PE+BPPA only", orgs(peMSP, MSPBPPA), false},
		{"BPPA+CAG+ACC without PE", orgs(MSPBPPA, MSPCAG, MSPACC), false},
		{"PE+CAG+ACC without BPPA", orgs(peMSP, MSPCAG, MSPACC), false},
		{"other PE org", orgs("OtherPE", MSPBPPA, MSPCAG), false},
	}
	for _, c := range cases {
		if got := satisfied(t, spe, spe.Rule, c.signers); got != c.want {
			t.Errorf("%s: satisfied = %v, want %v", c.name, got, c.want)
		}
	}
	// TENDER keeps PE AND BPPA through evaluation and award, and the AWARD policy never changes
	for _, b := range []string{"B1", "B2"} {
		e.reveal("T1", b)
	}
	e.ok(e.evaluate("T1", nil))
	e.ok(e.cc.ApproveAward(e.hope(openAt()+2), "T1"))
	if again := e.policyEnvelope("AWARD", "T1"); !proto.Equal(again, spe) {
		t.Fatal("award policy changed")
	}
	tp := e.policyEnvelope("TENDER", "T1")
	if tp.Rule.GetNOutOf().N != 3 || !satisfied(t, tp, tp.Rule, orgs(peMSP, MSPBPPA, MSPCAG)) || satisfied(t, tp, tp.Rule, orgs(peMSP, MSPBPPA)) || satisfied(t, tp, tp.Rule, orgs(peMSP, MSPCAG)) {
		t.Fatalf("TENDER policy %v", tp.Rule)
	}
}

func TestAwardStageWritesAwardKeyNotTender(t *testing.T) {
	e := newEnv(t)
	e.toOpened("T1", []int64{900000, 950000})
	for _, b := range []string{"B1", "B2"} {
		e.reveal("T1", b)
	}
	tender0, award0 := e.raw("TENDER", "T1"), e.raw("AWARD", "T1")
	steps := []struct {
		name string
		do   func() error
	}{
		{"R9 FinalizeEvaluation", func() error { return e.evaluate("T1", nil) }},
		{"R10 ApproveAward", func() error { return e.cc.ApproveAward(e.hope(openAt()+2), "T1") }},
		{"R13 FinalizeAward", func() error { return e.cc.FinalizeAward(e.anyone(openAt()+2+StandstillPeriod+SkewGrace), "T1") }},
		{"R14 RecordPerformanceSecurity", func() error {
			return e.cc.RecordPerformanceSecurity(e.bank(openAt()+3+StandstillPeriod), "T1", "PS", 1)
		}},
	}
	prev := award0
	for _, s := range steps {
		e.ok(s.do())
		if e.raw("TENDER", "T1") != tender0 {
			t.Errorf("%s wrote the TENDER key", s.name)
		}
		if cur := e.raw("AWARD", "T1"); cur == prev {
			t.Errorf("%s did not write the AWARD key", s.name)
		} else {
			prev = cur
		}
	}
	if tn := e.tender("T1"); tn.Status != StContracted || tn.WinnerBidderID != "B1" || tn.PerformanceSecRef != "PS" {
		t.Fatalf("merged view %+v", tn)
	}
}

func TestFailedEvaluationIsRecordedOnAwardKey(t *testing.T) {
	e := newEnv(t)
	e.toOpened("T1", []int64{900000})
	tender0 := e.raw("TENDER", "T1")
	// nobody revealed: after the reveal window evaluation fails the tender (no award)
	e.ok(e.fe(e.tec(openAt()+RevealWindow+1), "T1", estimate, e.estSalt(), nil))
	if e.tender("T1").Status != StFailed {
		t.Fatalf("status %s", e.tender("T1").Status)
	}
	if e.raw("TENDER", "T1") != tender0 {
		t.Fatal("evaluation wrote the TENDER key")
	}
}

func TestComplaintKeyPolicyIsBPPAAndCAG(t *testing.T) {
	e := newEnv(t)
	e.toEvaluated("T1", []int64{900000, 950000})
	evalT := openAt() + 2
	e.ok(e.cc.ApproveAward(e.hope(evalT), "T1"))
	e.fail(e.cc.FileComplaint(e.bidder(evalT+1, "B2"), "T1", "C1", "bad"), "groundsHash")
	key, _ := e.stub.CreateCompositeKey("COMPLAINT", []string{"T1", "C1"})
	if _, ok := e.stub.valParams[key]; ok {
		t.Fatal("policy set although the complaint was rejected")
	}
	e.ok(e.cc.FileComplaint(e.bidder(evalT+1, "B2"), "T1", "C1", hx("g")))
	spe := e.policyEnvelope("COMPLAINT", "T1", "C1")
	top := spe.Rule.GetNOutOf()
	if top == nil || top.N != 2 || len(top.Rules) != 2 {
		t.Fatalf("rule %v", spe.Rule)
	}
	cases := []struct {
		name    string
		signers map[string]bool
		want    bool
	}{
		{"BPPA+CAG", orgs(MSPBPPA, MSPCAG), true},
		{"BPPA only", orgs(MSPBPPA), false},
		{"CAG only", orgs(MSPCAG), false},
		{"BPPA+ACC", orgs(MSPBPPA, MSPACC), false},
		{"PE+BPPA", orgs(peMSP, MSPBPPA), false},
	}
	for _, c := range cases {
		if got := satisfied(t, spe, spe.Rule, c.signers); got != c.want {
			t.Errorf("%s: satisfied = %v, want %v", c.name, got, c.want)
		}
	}
}

// Complaint handling must not need the PE's peer: FileComplaint and a DISMISSED decision write
// COMPLAINT keys only; UPHELD additionally writes AWARD (to revert it) but never TENDER.
func TestComplaintsDoNotWriteTenderOrAward(t *testing.T) {
	e := newEnv(t)
	e.toEvaluated("T1", []int64{900000, 950000})
	evalT := openAt() + 2
	e.ok(e.cc.ApproveAward(e.hope(evalT), "T1"))
	tender0, award0 := e.raw("TENDER", "T1"), e.raw("AWARD", "T1")
	e.ok(e.cc.FileComplaint(e.bidder(evalT+1, "B2"), "T1", "C1", hx("g")))
	e.ok(e.cc.FileComplaint(e.bidder(evalT+1, "B1"), "T1", "C2", hx("g")))
	e.ok(e.cc.ResolveComplaint(e.panel(evalT+2), "T1", "C1", DecisionDismissed, hx("d")))
	if e.raw("TENDER", "T1") != tender0 || e.raw("AWARD", "T1") != award0 {
		t.Fatal("file/dismiss wrote TENDER or AWARD")
	}
	if tn := e.tender("T1"); tn.Status != StUnderReview || tn.OpenComplaints != 1 {
		t.Fatalf("derived status %+v", tn)
	}
	e.ok(e.cc.ResolveComplaint(e.panel(evalT+2), "T1", "C2", DecisionUpheld, hx("d")))
	// UPHELD writes COMPLAINT keys only (BPPA AND CAG): the PE's peer cannot veto it
	if e.raw("TENDER", "T1") != tender0 || e.raw("AWARD", "T1") != award0 {
		t.Fatal("upheld decision wrote TENDER or AWARD")
	}
	tn := e.tender("T1")
	if tn.Status != StOpened || tn.WinnerBidderID != "" || tn.WinningPrice != 0 || tn.StandstillEndsAt != 0 || tn.OpenComplaints != 0 || len(tn.NonResponsive) != 0 {
		t.Fatalf("reverted view %+v", tn)
	}
}

// UPHELD -> re-evaluation re-awards -> a second complaint cycle works end to end; the view is right in every state.
func TestUpheldReawardAndSecondComplaintCycle(t *testing.T) {
	e := newEnv(t)
	e.toEvaluated("T1", []int64{900000, 950000, 990000})
	evalT := openAt() + 2
	e.ok(e.cc.ApproveAward(e.hope(evalT), "T1"))
	if tn := e.tender("T1"); tn.Status != StAwardProposed || tn.WinnerBidderID != "B1" {
		t.Fatalf("%+v", tn)
	}
	e.ok(e.cc.FileComplaint(e.bidder(evalT+1, "B2"), "T1", "C1", hx("g")))
	if tn := e.tender("T1"); tn.Status != StUnderReview || tn.OpenComplaints != 1 || tn.WinnerBidderID != "B1" {
		t.Fatalf("%+v", tn)
	}
	e.ok(e.cc.ResolveComplaint(e.panel(evalT+2), "T1", "C1", DecisionUpheld, hx("d")))
	if tn := e.tender("T1"); tn.Status != StOpened || tn.WinnerBidderID != "" {
		t.Fatalf("%+v", tn)
	}
	// the reverted award cannot be proposed, finalized or complained about
	e.fail(e.cc.ApproveAward(e.hope(evalT+3), "T1"), "EVALUATED")
	e.fail(e.cc.FinalizeAward(e.anyone(evalT+StandstillPeriod+9), "T1"), "AWARD_PROPOSED")
	e.fail(e.cc.FileComplaint(e.bidder(evalT+3, "B3"), "T1", "C9", hx("g")), "AWARD_PROPOSED")
	// re-evaluation excluding the previous winner re-awards
	e.ok(e.fe(e.tec(evalT+3), "T1", estimate, e.estSalt(), []string{"B1"}))
	if tn := e.tender("T1"); tn.Status != StEvaluated || tn.WinnerBidderID != "B2" || tn.OpenComplaints != 0 {
		t.Fatalf("%+v", tn)
	}
	e.ok(e.cc.ApproveAward(e.hope(evalT+4), "T1"))
	tn := e.tender("T1")
	if tn.Status != StAwardProposed || tn.WinnerBidderID != "B2" || tn.StandstillEndsAt != evalT+4+StandstillPeriod {
		t.Fatalf("old UPHELD complaint leaked into the new cycle: %+v", tn)
	}
	// second cycle: dismissed complaint, then the award goes through
	e.ok(e.cc.FileComplaint(e.bidder(evalT+5, "B3"), "T1", "C2", hx("g")))
	e.ok(e.cc.ResolveComplaint(e.panel(evalT+6), "T1", "C2", DecisionDismissed, hx("d")))
	if e.tender("T1").Status != StAwardProposed {
		t.Fatalf("%+v", e.tender("T1"))
	}
	e.ok(e.cc.FinalizeAward(e.anyone(evalT+4+StandstillPeriod+SkewGrace), "T1"))
	if tn := e.tender("T1"); tn.Status != StAwarded || tn.WinnerBidderID != "B2" {
		t.Fatalf("%+v", tn)
	}
	// and a second UPHELD in the second cycle also reverts it
	e2 := newEnv(t)
	e2.toEvaluated("T2", []int64{900000, 950000})
	e2.ok(e2.cc.ApproveAward(e2.hope(evalT), "T2"))
	e2.ok(e2.cc.FileComplaint(e2.bidder(evalT+1, "B2"), "T2", "C1", hx("g")))
	e2.ok(e2.cc.ResolveComplaint(e2.panel(evalT+2), "T2", "C1", DecisionUpheld, hx("d")))
	e2.ok(e2.fe(e2.tec(evalT+3), "T2", estimate, e2.estSalt(), []string{"B1"}))
	e2.ok(e2.cc.ApproveAward(e2.hope(evalT+4), "T2"))
	e2.ok(e2.cc.FileComplaint(e2.bidder(evalT+5, "B1"), "T2", "C2", hx("g")))
	e2.ok(e2.cc.ResolveComplaint(e2.panel(evalT+6), "T2", "C2", DecisionUpheld, hx("d")))
	if tn := e2.tender("T2"); tn.Status != StOpened || tn.WinnerBidderID != "" {
		t.Fatalf("%+v", tn)
	}
}

// Bidders are enrolled by BPPA's CA: a BIDDER cert from any other MSP is rejected.
func TestBidderRoleOnlyFromBPPA(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	e.publish("T1", 1)
	foreign := e.ctx(t0+day, RoleBidder, "BidderMSP", "id-B1", "B1")
	c := BidCommitment("T1", "B1", 900000, hx("s"))
	e.fail(e.cc.SubmitBid(foreign, "T1", c, "cid"), "MSP")
	e.fail(e.cc.FileComplaint(e.ctx(t0+day, RoleBidder, "BidderMSP", "id-B1", "B1"), "T1", "C1", hx("g")), "MSP")
	e.ok(e.cc.SubmitBid(e.bidder(t0+day, "B1"), "T1", c, "cid"))
}

func TestRevertedAwardRejectsLaterStages(t *testing.T) {
	e := newEnv(t)
	e.toEvaluated("T1", []int64{900000, 950000})
	evalT := openAt() + 2
	e.ok(e.cc.ApproveAward(e.hope(evalT), "T1"))
	// C1 sorts before C2; C2 is upheld, so the still OPEN C1 must end MOOT with no open complaint left
	e.ok(e.cc.FileComplaint(e.bidder(evalT+1, "B1"), "T1", "C1", hx("g")))
	e.ok(e.cc.FileComplaint(e.bidder(evalT+1, "B2"), "T1", "C2", hx("g")))
	e.ok(e.cc.ResolveComplaint(e.panel(evalT+2), "T1", "C2", DecisionUpheld, hx("d")))
	cs, err := e.cc.ListComplaints(e.anyone(t0), "T1")
	e.okQ(err)
	if len(cs) != 2 || cs[0].Status != CpMoot || cs[1].Status != CpUpheld {
		t.Fatalf("%+v", cs)
	}
	if tn := e.tender("T1"); tn.Status != StOpened || tn.OpenComplaints != 0 {
		t.Fatalf("%+v", tn)
	}
	late := evalT + 100*StandstillPeriod
	e.fail(e.cc.RecordPerformanceSecurity(e.bank(evalT+3), "T1", "PS", 1), "AWARDED")
	e.fail(e.cc.FlagAwardLapsed(e.anyone(late), "T1"), "AWARDED")
	e.fail(e.cc.ApproveMilestone(e.ctx(late, RoleEngineer, peMSP, "eng1", ""), "T1", 1, hx("ev")), "CONTRACTED")
}

func TestTOCMembersMustBelongToPEBPPAOrCAG(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	e.publish("T1", 1)
	e.bid("T1", "B1", 900000)
	e.secure("T1", "B1")
	e.close("T1")
	foreign := e.ctx(openAt(), RoleTOCMember, "OtherOrgMSP", "tocx", "")
	e.fail(e.cc.ApproveOpening(foreign, "T1"), "MSP")
	e.ok(e.cc.ApproveOpening(e.ctx(openAt(), RoleTOCMember, peMSP, "toc-pe", ""), "T1"))
	e.ok(e.cc.ApproveOpening(e.ctx(openAt(), RoleTOCMember, MSPCAG, "toc-cag", ""), "T1"))
	e.ok(e.cc.ApproveOpening(e.toc(openAt(), 3), "T1"))
	salt := e.salts["T1B1"]
	price := e.prices["T1B1"]
	_, err := e.cc.RevealBid(e.ctx(openAt()+1, RoleTOCMember, "OtherOrgMSP", "tocx", ""), "T1", "B1", price, salt)
	e.fail(err, "MSP")
	// a foreign-MSP BIDDER cannot reveal its own bid, a TOC member of the PE can
	_, err = e.cc.RevealBid(e.ctx(openAt()+1, RoleBidder, "BidderMSP", "id-B1", "B1"), "T1", "B1", price, salt)
	e.fail(err, "only the bidder")
	_, err = e.cc.RevealBid(e.ctx(openAt()+1, RoleTOCMember, peMSP, "toc-pe", ""), "T1", "B1", price, salt)
	e.okQ(err)
}

func TestFlagDetailNamesEvaluationRound(t *testing.T) {
	e := newEnv(t)
	e.toEvaluated("T1", []int64{100000, 950000}) // 100000 is abnormally low against the 1,000,000 estimate
	fl, err := e.cc.ListFlags(e.anyone(t0), "T1")
	e.okQ(err)
	found := false
	for _, f := range fl {
		if f.Code == FlagAbnormallyLow {
			found = true
			if !strings.HasPrefix(f.Detail, "round 1: ") {
				t.Fatalf("detail %q", f.Detail)
			}
		}
	}
	if !found {
		t.Fatal("no ABNORMALLY_LOW flag")
	}
}

func TestMissingAwardKeyIsAnError(t *testing.T) {
	e := newEnv(t)
	e.publish("T1", 1)
	key, _ := e.stub.CreateCompositeKey("AWARD", []string{"T1"})
	delete(e.stub.state, key)
	_, err := e.cc.GetTender(e.anyone(t0), "T1")
	e.fail(err, "award")
}

func TestUpheldThenFailedReevaluation(t *testing.T) {
	e := newEnv(t)
	e.toEvaluated("T1", []int64{900000, 950000})
	evalT := openAt() + 2
	e.ok(e.cc.ApproveAward(e.hope(evalT), "T1"))
	e.ok(e.cc.FileComplaint(e.bidder(evalT+1, "B2"), "T1", "C1", hx("g")))
	e.ok(e.cc.ResolveComplaint(e.panel(evalT+2), "T1", "C1", DecisionUpheld, hx("d")))
	if e.tender("T1").Status != StOpened {
		t.Fatalf("%+v", e.tender("T1"))
	}
	e.ok(e.fe(e.tec(evalT+3), "T1", estimate, e.estSalt(), []string{"B1", "B2"}))
	tn := e.tender("T1")
	if tn.Status != StFailed || tn.WinnerBidderID != "" || tn.WinningPrice != 0 || tn.StandstillEndsAt != 0 {
		t.Fatalf("%+v", tn)
	}
	if !e.hasFlag("T1", FlagNoResponsiveBid) {
		t.Fatal("NO_RESPONSIVE_BID flag missing")
	}
	e.fail(e.cc.ApproveAward(e.hope(evalT+4), "T1"), "EVALUATED")
}

func TestPublishRejectsOversightOrgsAsProcuringEntity(t *testing.T) {
	e := newEnv(t)
	est := EstimateCommitment("T", estimate, e.estSalt())
	for _, m := range []string{MSPBPPA, MSPCAG, MSPACC} {
		ctx := e.ctx(t0, RolePEOfficial, m, "pe-"+m, "")
		err := e.cc.PublishTender(ctx, "T-"+m, "Title", "OTM", hx("d"), est, secAmt, 2, closingOf(), openingOf())
		e.fail(err, "procuring entity")
		if e.raw("TENDER", "T-"+m) != "" || e.raw("AWARD", "T-"+m) != "" {
			t.Fatalf("%s: state written", m)
		}
	}
}

// The merged GetTender view keeps the pre-split JSON shape: same keys, arrays never null.
func TestGetTenderViewShapeIsStable(t *testing.T) {
	e := newEnv(t)
	e.publish("T1", 1)
	raw, err := json.Marshal(e.tender("T1"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range strings.Fields("docType tenderID peMSP title method docHash estimateCommitment officialEstimate bidSecurityAmount minBidders publishedAt closingAt openingAt status version amendments openingApprovals openingMSPs milestones winnerBidderID winningPrice nonResponsive standstillEndsAt openComplaints awardedAt contractedAt performanceSecurityRef") {
		if _, ok := m[k]; !ok {
			t.Errorf("key %q missing from GetTender view", k)
		}
	}
	for _, k := range []string{"amendments", "openingApprovals", "openingMSPs", "nonResponsive", "milestones"} {
		if _, ok := m[k].([]any); !ok {
			t.Errorf("%s = %v, want an array", k, m[k])
		}
	}
	if len(m) != 27 {
		t.Errorf("%d keys, want 27", len(m))
	}
}

func TestPolicyWriteFailuresPropagate(t *testing.T) {
	e := newEnv(t)
	est := EstimateCommitment("T1", estimate, e.estSalt())
	e.registerPE(peMSP)
	e.stub.valErr = errors.New("ledger refused policy")
	e.fail(e.cc.PublishTender(e.pe(t0), "T1", "Title", "OTM", hx("d"), est, secAmt, 2, closingOf(), openingOf()), "refused policy")
	e.stub.valErr = nil
	e.toEvaluated("T2", []int64{900000})
	e.ok(e.cc.ApproveAward(e.hope(openAt()+2), "T2"))
	e.stub.valErr = errors.New("ledger refused policy")
	e.fail(e.cc.FileComplaint(e.bidder(openAt()+3, "B1"), "T2", "C1", hx("g")), "refused policy")
}
