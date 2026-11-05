package main

import (
	"errors"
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

// satisfied evaluates a signature policy against a set of signing orgs (each signing as a peer).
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
	// before evaluation the TENDER key still carries PE AND BPPA only
	pre := e.policyEnvelope("TENDER", "T1")
	if !satisfied(t, pre, pre.Rule, orgs(peMSP, MSPBPPA)) {
		t.Fatal("PE+BPPA must satisfy the tender policy before the award stage")
	}
	for _, b := range []string{"B1", "B2"} {
		e.reveal("T1", b)
	}
	e.ok(e.evaluate("T1", nil))

	spe := e.policyEnvelope("TENDER", "T1")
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
	// the policy survives the later award steps
	e.ok(e.cc.ApproveAward(e.hope(openingOf()+2), "T1"))
	if again := e.policyEnvelope("TENDER", "T1"); !proto.Equal(again, spe) {
		t.Fatal("award policy changed by ApproveAward")
	}
}

func TestFailedEvaluationLeavesTenderPolicy(t *testing.T) {
	e := newEnv(t)
	e.toOpened("T1", []int64{900000})
	// nobody revealed: after the reveal window evaluation fails the tender (no award)
	e.ok(e.cc.FinalizeEvaluation(e.tec(openingOf()+RevealWindow+1), "T1", estimate, e.estSalt(), nil))
	if e.tender("T1").Status != StFailed {
		t.Fatalf("status %s", e.tender("T1").Status)
	}
	if spe := e.policyEnvelope("TENDER", "T1"); spe.Rule.GetNOutOf().N != 2 {
		t.Fatalf("a failed tender has no award; policy %v", spe.Rule)
	}
}

func TestComplaintKeyPolicyIsBPPAAndCAG(t *testing.T) {
	e := newEnv(t)
	e.toEvaluated("T1", []int64{900000, 950000})
	evalT := openingOf() + 2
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

func TestPolicyWriteFailuresPropagate(t *testing.T) {
	e := newEnv(t)
	ids := e.toOpened("T1", []int64{900000, 950000})
	for _, b := range ids {
		e.reveal("T1", b)
	}
	e.stub.valErr = errors.New("ledger refused policy")
	e.fail(e.evaluate("T1", nil), "refused policy")
	e.stub.valErr = nil
	e.ok(e.evaluate("T1", nil))
	e.ok(e.cc.ApproveAward(e.hope(openingOf()+2), "T1"))
	e.stub.valErr = errors.New("ledger refused policy")
	e.fail(e.cc.FileComplaint(e.bidder(openingOf()+3, "B2"), "T1", "C1", hx("g")), "refused policy")
}
