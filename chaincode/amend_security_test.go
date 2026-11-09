package main

import "testing"

// Regression for the bank re-issue flow: AmendTender resets securityVerified (the old securityRef
// stays on the bid), and a fresh RecordBidSecurity must then succeed and verify the bid again.
func TestAmendResetsSecurityThenRecordBidSecuritySucceedsAgain(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	e.publish("T1", 1)
	e.bid("T1", "B1", 10)
	e.ok(e.cc.RecordBidSecurity(e.bank(t0+day), "T1", "B1", "BG1", secAmt, closingOf()+120*day))
	e.ok(e.cc.AmendTender(e.pe(t0+2*day), "T1", hx("d2"), closingOf()+5*day, hx("why")))
	b, _ := e.cc.GetBid(e.reader(t0), "T1", "B1")
	if b.SecurityVerified || b.SecurityRef != "BG1" {
		t.Fatalf("after amend: verified=%v ref=%q (want false, BG1)", b.SecurityVerified, b.SecurityRef)
	}
	e.ok(e.cc.RecordBidSecurity(e.bank(t0+3*day), "T1", "B1", "BG2", secAmt, closingOf()+200*day))
	b, _ = e.cc.GetBid(e.reader(t0), "T1", "B1")
	if !b.SecurityVerified || b.SecurityRef != "BG2" {
		t.Fatalf("after re-record: verified=%v ref=%q (want true, BG2)", b.SecurityVerified, b.SecurityRef)
	}
}
