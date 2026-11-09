package main

import (
	"strings"
	"testing"
)

func TestRegisterOpeningKeyRules(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	e.registerPE(peMSP)
	e.ok(e.cc.PublishTender(e.pe(t0), "T1", "x", "OTM", hx("d"), EstimateCommitment("T1", estimate, e.estSalt()), secAmt, 2, closingOf(), openingOf()))
	k := hx("key")
	// only a BPPA registrar
	e.fail(e.cc.RegisterOpeningKey(e.pe(t0), "T1", k), "role")
	e.fail(e.cc.RegisterOpeningKey(e.ctx(t0, RoleRegistrar, peMSP, "r", ""), "T1", k), "MSP")
	e.fail(e.cc.RegisterOpeningKey(e.registrar(t0), "T1", "short"), "pubKeySHA256")
	e.fail(e.cc.RegisterOpeningKey(e.registrar(t0), "NOPE", k), "not found")
	e.ok(e.cc.RegisterOpeningKey(e.registrar(t0+5), "T1", k))
	if e.stub.eventName != EvtOpeningKeyRegistered {
		t.Fatal(e.stub.eventName)
	}
	// write-once, also against the PE or another registrar
	e.fail(e.cc.RegisterOpeningKey(e.registrar(t0), "T1", hx("other")), "already registered")
	got, err := e.cc.GetOpeningKey(e.anyone(t0), "T1")
	e.okQ(err)
	if got.SHA256 != k || got.RegisteredBy != "reg1" || got.RegisteredAt != t0+5 || got.TenderID != "T1" {
		t.Fatalf("%+v", got)
	}
	// AmendTender does not touch it
	e.ok(e.cc.AmendTender(e.pe(t0+day), "T1", hx("newdoc"), closingOf()+3*day, hx("why")))
	got, _ = e.cc.GetOpeningKey(e.anyone(t0), "T1")
	if got.SHA256 != k {
		t.Fatal("AmendTender changed the opening key")
	}
	if _, err := e.cc.GetOpeningKey(e.anyone(t0), "T2"); err == nil || !strings.Contains(err.Error(), "no opening key") {
		t.Fatalf("missing key query: %v", err)
	}
}

func TestOpeningKeyOnlyWhilePublished(t *testing.T) {
	e := newEnv(t)
	e.registerPE(peMSP)
	e.ok(e.cc.PublishTender(e.pe(t0), "T2", "x", "OTM", hx("d"), EstimateCommitment("T2", estimate, e.estSalt()), secAmt, 2, closingOf(), openingOf()))
	e.close("T2") // no bids: FAILED
	e.fail(e.cc.RegisterOpeningKey(e.registrar(closingOf()), "T2", hx("late")), "PUBLISHED")
}

func TestSubmitBidNeedsRegisteredOpeningKey(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	e.registerPE(peMSP)
	e.ok(e.cc.PublishTender(e.pe(t0), "T1", "x", "OTM", hx("d"), EstimateCommitment("T1", estimate, e.estSalt()), secAmt, 2, closingOf(), openingOf()))
	c := BidCommitment("T1", "B1", 5, hx("s"))
	e.fail(e.cc.SubmitBid(e.bidder(t0+day, "B1"), "T1", c, "cid"), "no opening key is registered")
	e.ok(e.cc.RegisterOpeningKey(e.registrar(t0), "T1", hx("k")))
	e.ok(e.cc.SubmitBid(e.bidder(t0+day, "B1"), "T1", c, "cid"))
}

func TestOpeningKeyPolicyIsBPPAAndCAG(t *testing.T) {
	e := newEnv(t)
	e.publish("T1", 2)
	spe := e.policyEnvelope(objOpenKey, "T1")
	rule := spe.Rule
	cases := []struct {
		signers map[string]bool
		want    bool
	}{
		{map[string]bool{MSPBPPA: true, MSPCAG: true}, true},
		{map[string]bool{MSPBPPA: true, peMSP: true}, false}, // PE cannot rewrite the key
		{map[string]bool{peMSP: true, MSPCAG: true}, false},
		{map[string]bool{MSPBPPA: true}, false},
		{map[string]bool{peMSP: true, MSPBank: true, "BCCMSP": true}, false},
	}
	for i, c := range cases {
		if got := satisfied(t, spe, rule, c.signers); got != c.want {
			t.Errorf("case %d: satisfied=%v want %v", i, got, c.want)
		}
	}
}
