package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"testing"

	"github.com/hyperledger/fabric-chaincode-go/v2/pkg/statebased"
	"github.com/hyperledger/fabric-contract-api-go/v2/contractapi"
	mspproto "github.com/hyperledger/fabric-protos-go-apiv2/msp"
	"google.golang.org/protobuf/proto"
)

const (
	t0       = int64(1_700_000_000)
	day      = SecondsPerDay
	peMSP    = "PEOrg1MSP"
	estimate = int64(1_000_000)
	secAmt   = int64(5000)
)

type env struct {
	t      *testing.T
	stub   *fakeStub
	cc     *ProcureContract
	salts  map[string]string
	prices map[string]int64
}

func newEnv(t *testing.T) *env {
	return &env{t: t, stub: newFakeStub(), cc: &ProcureContract{}, salts: map[string]string{}, prices: map[string]int64{}}
}

func hx(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

// ctx builds the caller context for one transaction at time ts.
func (e *env) ctx(ts int64, role, msp, id, bidderID string) *fakeCtx {
	e.stub.discard()
	e.stub.ts = ts
	e.stub.events = 0
	e.stub.eventName, e.stub.eventData = "", nil
	attrs := map[string]string{"role": role}
	if bidderID != "" {
		attrs["bidderId"] = bidderID
	}
	cert := "cert-" + id
	if bidderID != "" {
		cert = "cert-" + bidderID // hx("cert-"+B) is the fingerprint e.register stores
	}
	return &fakeCtx{stub: e.stub, id: &fakeID{id: id, msp: msp, attrs: attrs, certRaw: cert}}
}

func (e *env) registrar(ts int64) *fakeCtx { return e.ctx(ts, RoleRegistrar, MSPBPPA, "reg1", "") }
func (e *env) pe(ts int64) *fakeCtx        { return e.ctx(ts, RolePEOfficial, peMSP, "pe1", "") }
func (e *env) bidder(ts int64, b string) *fakeCtx {
	return e.ctx(ts, RoleBidder, MSPBPPA, "id-"+b, b)
}
func (e *env) bank(ts int64) *fakeCtx { return e.ctx(ts, RoleOracleBank, MSPBank, "bank1", "") }

// toc returns TOC member n; members come from distinct orgs, as the opening quorum requires.
func (e *env) toc(ts int64, n int) *fakeCtx {
	msps := []string{MSPBPPA, MSPCAG, MSPACC, MSPBCC}
	return e.ctx(ts, RoleTOCMember, msps[(n-1)%len(msps)], fmt.Sprintf("toc%d", n), "")
}

// reader may see bidder identities before opening (BPPA review panel).
func (e *env) reader(ts int64) *fakeCtx { return e.panel(ts) }
func (e *env) tec(ts int64) *fakeCtx    { return e.ctx(ts, RoleTECChair, peMSP, "tec1", "") }
func (e *env) hope(ts int64) *fakeCtx   { return e.ctx(ts, RoleHOPE, peMSP, "hope1", "") }
func (e *env) panel(ts int64) *fakeCtx  { return e.ctx(ts, RoleReviewPanel, MSPBPPA, "panel1", "") }
func (e *env) anyone(ts int64) *fakeCtx {
	return e.ctx(ts, "NOBODY", "OtherMSP", "x", "")
}

// ok asserts success and (for mutating calls) exactly one event.
func (e *env) ok(err error) {
	e.t.Helper()
	if err == nil {
		e.stub.commit()
	}
	if err != nil {
		e.t.Fatalf("unexpected error: %v", err)
	}
	if e.stub.events != 1 {
		e.t.Fatalf("expected exactly 1 event, got %d", e.stub.events)
	}
}
func (e *env) okQ(err error) {
	e.t.Helper()
	e.stub.commit()
	if err != nil {
		e.t.Fatalf("unexpected error: %v", err)
	}
}
func (e *env) fail(err error, contains string) {
	e.t.Helper()
	e.stub.discard() // a failed tx leaves no writes
	if err == nil {
		e.t.Fatalf("expected error containing %q, got nil", contains)
	}
	if !strings.Contains(err.Error(), contains) {
		e.t.Fatalf("error %q does not contain %q", err, contains)
	}
}

func (e *env) estSalt() string { return hx("est-salt") }

func closingOf() int64 { return t0 + 30*day }
func openingOf() int64 { return closingOf() + day }

// closeAt / openAt: first moment state-advancing calls are accepted (deadline + clock-skew grace).
func closeAt() int64 { return closingOf() + SkewGrace }
func openAt() int64  { return openingOf() + SkewGrace }

// fe calls FinalizeEvaluation with a one-milestone schedule equal to the expected winning price: the
// lowest price among revealed, secured bids that are not listed as non-responsive. If there is none,
// any schedule will do.
func (e *env) fe(ctx *fakeCtx, tid string, est int64, salt string, nonResp []string) error {
	var win int64 = 1
	bids, _ := listBids(e.stub, tid)
	for _, b := range bids {
		if b.Status == BsRevealed && b.SecurityVerified && !inList(nonResp, b.BidderID) && (win == 1 || b.Price < win) {
			win = b.Price
		}
	}
	return e.cc.FinalizeEvaluation(ctx, tid, est, salt, nonResp, []int64{win})
}

func (e *env) register(ids ...string) {
	for _, b := range ids {
		e.ok(e.cc.RegisterBidder(e.registrar(t0), b, hx("reg-"+b), hx("cert-"+b)))
	}
}

func (e *env) registerPE(msp string) {
	e.ok(e.cc.RegisterProcuringEntity(e.registrar(t0), msp))
}

func (e *env) publish(tid string, minBidders int) {
	e.registerPE(peMSP)
	e.ok(e.cc.PublishTender(e.pe(t0), tid, "Road repair", "OTM", hx("doc-"+tid),
		EstimateCommitment(tid, estimate, e.estSalt()), secAmt, minBidders, closingOf(), openingOf()))
	e.ok(e.cc.RegisterOpeningKey(e.registrar(t0), tid, hx("opening-key-"+tid)))
}

func (e *env) bid(tid, b string, price int64) {
	e.salts[tid+b] = hx("salt-" + tid + b)
	e.prices[tid+b] = price
	c := BidCommitment(tid, b, price, e.salts[tid+b])
	e.ok(e.cc.SubmitBid(e.bidder(t0+day, b), tid, c, "cid-"+b))
}

func (e *env) secure(tid, b string) {
	e.ok(e.cc.RecordBidSecurity(e.bank(t0+2*day), tid, b, "BG-"+b, secAmt, closingOf()+120*day))
}

func (e *env) close(tid string) { e.ok(e.cc.CloseTender(e.anyone(closeAt()), tid)) }

func (e *env) open(tid string) {
	for n := 1; n <= 3; n++ {
		e.ok(e.cc.ApproveOpening(e.toc(openAt(), n), tid))
	}
}

func (e *env) reveal(tid, b string) string {
	st, err := e.cc.RevealBid(e.bidder(openAt()+1, b), tid, b, e.prices[tid+b], e.salts[tid+b])
	e.ok(err)
	return st
}

func (e *env) evaluate(tid string, nonResp []string) error {
	return e.fe(e.tec(openAt()+2), tid, estimate, e.estSalt(), nonResp)
}

// toOpened: register, publish, bid+secure for each price (bidders B1..Bn), close, open (no reveals).
func (e *env) toOpened(tid string, prices []int64) []string {
	var ids []string
	for i := range prices {
		ids = append(ids, fmt.Sprintf("B%d", i+1))
	}
	e.register(ids...)
	e.publish(tid, 1)
	for i, p := range prices {
		e.bid(tid, ids[i], p)
		e.secure(tid, ids[i])
	}
	e.close(tid)
	e.open(tid)
	return ids
}

func (e *env) toEvaluated(tid string, prices []int64) []string {
	ids := e.toOpened(tid, prices)
	for _, b := range ids {
		e.reveal(tid, b)
	}
	e.ok(e.evaluate(tid, nil))
	return ids
}

func (e *env) tender(tid string) *Tender {
	e.t.Helper()
	tn, err := e.cc.GetTender(e.anyone(t0), tid)
	e.okQ(err)
	return tn
}

func (e *env) flags(tid string) []string {
	e.t.Helper()
	fl, err := e.cc.ListFlags(e.anyone(t0), tid)
	e.okQ(err)
	var out []string
	for _, f := range fl {
		out = append(out, f.Code+":"+f.Subject)
	}
	return out
}

func (e *env) hasFlag(tid, code string) bool {
	for _, f := range e.flags(tid) {
		if strings.HasPrefix(f, code+":") {
			return true
		}
	}
	return false
}

func (e *env) standstillEnd(tid string) int64 { return e.tender(tid).StandstillEndsAt }

// ---------------------------------------------------------------------------

func happyPath(t *testing.T) *env {
	e := newEnv(t)
	tid := "T1"
	e.toEvaluated(tid, []int64{900000, 950000, 880000})
	tn := e.tender(tid)
	if tn.Status != StEvaluated || tn.WinnerBidderID != "B3" || tn.WinningPrice != 880000 {
		t.Fatalf("evaluation result: %+v", tn)
	}
	evalT := openAt() + 2
	e.ok(e.cc.ApproveAward(e.hope(evalT), tid))
	if e.stub.eventName != EvtNotificationOfIntention {
		t.Fatalf("event %s", e.stub.eventName)
	}
	end := e.standstillEnd(tid)
	if end != evalT+7*day {
		t.Fatalf("standstill end %d", end)
	}
	e.ok(e.cc.FinalizeAward(e.anyone(end+SkewGrace), tid))
	if e.stub.eventName != EvtNOAIssued {
		t.Fatalf("event %s", e.stub.eventName)
	}
	tn = e.tender(tid)
	if tn.Status != StAwarded || tn.AwardedAt != end+SkewGrace {
		t.Fatalf("award: %+v", tn)
	}
	// stretch: contract, milestone, payment
	e.ok(e.cc.RecordPerformanceSecurity(e.bank(end+day), tid, "PS-1", 88000))
	if e.tender(tid).Status != StContracted {
		t.Fatal("not contracted")
	}
	e.ok(e.cc.ApproveMilestone(e.ctx(end+2*day, RoleEngineer, peMSP, "eng1", ""), tid, 1, hx("ev1")))
	if e.stub.eventName != EvtMilestoneApprovalRecorded {
		t.Fatalf("event %s", e.stub.eventName)
	}
	e.ok(e.cc.ApproveMilestone(e.ctx(end+3*day, RoleMonitor, MSPCivil, "mon1", ""), tid, 1, hx("ev1")))
	if e.stub.eventName != EvtPaymentRequested {
		t.Fatalf("event %s", e.stub.eventName)
	}
	e.ok(e.cc.RecordPayment(e.ctx(end+5*day, RoleOracleIBAS, MSPFinance, "ibas1", ""), tid, 1, "PAY-1"))
	ms, err := e.cc.GetMilestone(e.anyone(t0), tid, 1)
	e.okQ(err)
	if ms.Status != MsPaid || e.hasFlag(tid, FlagLatePayment) {
		t.Fatalf("milestone %+v flags %v", ms, e.flags(tid))
	}
	return e
}

func TestHappyPathToPaid(t *testing.T) { happyPath(t) }

func TestDeterministicStateAcrossRuns(t *testing.T) {
	a, b := happyPath(t), happyPath(t)
	if !reflect.DeepEqual(a.stub.state, b.stub.state) {
		t.Fatal("two identical runs produced different world state")
	}
}

func TestPublishValidationAndEndorsementPolicy(t *testing.T) {
	e := newEnv(t)
	good := func(ctx *fakeCtx, tid, method string, closing, opening int64, doc, est string) error {
		return e.cc.PublishTender(ctx, tid, "Title", method, doc, est, secAmt, 2, closing, opening)
	}
	est := EstimateCommitment("T", estimate, e.estSalt())
	e.registerPE(peMSP)
	e.fail(good(e.pe(t0), "T", "XXX", closingOf(), openingOf(), hx("d"), est), "method")
	e.fail(good(e.pe(t0), "T", "OTM", t0+27*day, t0+28*day, hx("d"), est), "tender period")
	e.fail(good(e.pe(t0), "T", "OTM", closingOf(), closingOf()-1, hx("d"), est), "openingAt")
	e.fail(good(e.pe(t0), "T", "OTM", closingOf(), openingOf(), "nothex", est), "docHash")
	e.fail(good(e.pe(t0), "T", "OTM", closingOf(), openingOf(), hx("d"), "nothex"), "estimateCommitment")
	e.fail(good(e.pe(t0), "T|1", "OTM", closingOf(), openingOf(), hx("d"), est), "'|'")
	e.fail(good(e.bidder(t0, "B1"), "T", "OTM", closingOf(), openingOf(), hx("d"), est), "role")
	// LTM / RFQ shorter periods are accepted
	e.ok(good(e.pe(t0), "T2", "LTM", t0+14*day, t0+15*day, hx("d"), EstimateCommitment("T2", estimate, e.estSalt())))
	e.ok(good(e.pe(t0), "T3", "RFQ", t0+7*day, t0+7*day, hx("d"), EstimateCommitment("T3", estimate, e.estSalt())))
	e.ok(good(e.pe(t0), "T", "OTM", closingOf(), openingOf(), hx("d"), est))
	if e.stub.eventName != EvtTenderPublished {
		t.Fatal(e.stub.eventName)
	}
	e.fail(good(e.pe(t0), "T", "OTM", closingOf(), openingOf(), hx("d"), est), "already exists")

	key, _ := e.stub.CreateCompositeKey("TENDER", []string{"T"})
	pol, ok := e.stub.valParams[key]
	if !ok {
		t.Fatal("no key-level endorsement policy set")
	}
	ep, err := statebased.NewStateEP(pol)
	if err != nil {
		t.Fatal(err)
	}
	orgs := ep.ListOrgs()
	if len(orgs) != 3 || !inList(orgs, peMSP) || !inList(orgs, MSPBPPA) || !inList(orgs, MSPCAG) {
		t.Fatalf("policy orgs %v: want PE, BPPA and CAG", orgs)
	}
	tn := e.tender("T")
	if tn.Status != StPublished || tn.Version != 1 || tn.PEMSP != peMSP {
		t.Fatalf("%+v", tn)
	}
}

func TestRegistrationRules(t *testing.T) {
	e := newEnv(t)
	e.ok(e.cc.RegisterBidder(e.registrar(t0), "B1", hx("r"), hx("c")))
	e.fail(e.cc.RegisterBidder(e.registrar(t0), "B1", hx("r"), hx("c")), "already")
	e.fail(e.cc.RegisterBidder(e.registrar(t0), "B|2", hx("r"), hx("c")), "'|'")
	e.fail(e.cc.RegisterBidder(e.registrar(t0), "B2", "bad", hx("c")), "regNoHash")
	e.fail(e.cc.RegisterBidder(e.registrar(t0), "B2", hx("r"), ""), "certFingerprint")
	// wrong role and wrong MSP
	e.fail(e.cc.RegisterBidder(e.pe(t0), "B3", hx("r"), hx("c")), "role")
	e.fail(e.cc.RegisterBidder(e.ctx(t0, RoleRegistrar, peMSP, "r", ""), "B3", hx("r"), hx("c")), "MSP")
}

func TestLateBidRejected(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	e.publish("T1", 1)
	c := BidCommitment("T1", "B1", 100, hx("s"))
	e.fail(e.cc.SubmitBid(e.bidder(closingOf(), "B1"), "T1", c, "cid"), "closed")
	e.fail(e.cc.SubmitBid(e.bidder(closingOf()+5, "B1"), "T1", c, "cid"), "closed")
	e.ok(e.cc.SubmitBid(e.bidder(closingOf()-1, "B1"), "T1", c, "cid"))
	e.fail(e.cc.SubmitBid(e.bidder(t0+day, "B1"), "T1", "short", "cid"), "commitment")
	e.fail(e.cc.SubmitBid(e.bidder(t0+day, "B1"), "T1", c, ""), "packageCID")
	e.fail(e.cc.SubmitBid(e.bidder(t0+day, "B1"), "NOPE", c, "cid"), "not found")
}

func TestUnregisteredAndDebarredBiddersRejected(t *testing.T) {
	e := newEnv(t)
	e.register("B1", "B2")
	e.publish("T1", 1)
	c := BidCommitment("T1", "B9", 100, hx("s"))
	e.fail(e.cc.SubmitBid(e.bidder(t0+day, "B9"), "T1", c, "cid"), "not registered")
	// debarred until t0+10d
	e.ok(e.cc.DebarBidder(e.registrar(t0+day), "B2", t0+10*day, "ORDER-1"))
	c2 := BidCommitment("T1", "B2", 100, hx("s"))
	e.fail(e.cc.SubmitBid(e.bidder(t0+2*day, "B2"), "T1", c2, "cid"), "debarred")
	// after the debarment lapsed the bidder may bid again
	e.ok(e.cc.SubmitBid(e.bidder(t0+11*day, "B2"), "T1", c2, "cid"))
	// debar validation
	e.fail(e.cc.DebarBidder(e.registrar(t0+day), "B1", t0, "O"), "future")
	e.fail(e.cc.DebarBidder(e.registrar(t0+day), "NOPE", t0+99*day, "O"), "not registered")
	e.fail(e.cc.DebarBidder(e.registrar(t0+day), "B1", t0+99*day, ""), "orderRef")
	e.fail(e.cc.DebarBidder(e.bidder(t0+day, "B1"), "B1", t0+99*day, "O"), "role")
	// a BIDDER cert without bidderId attribute cannot bid
	e.fail(e.cc.SubmitBid(e.ctx(t0+day, RoleBidder, MSPBPPA, "z", ""), "T1", c, "cid"), "bidderId")
}

func TestBidReplaceWithdrawAndSecurity(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	e.publish("T1", 1)
	e.bid("T1", "B1", 500)
	// security validation
	e.fail(e.cc.RecordBidSecurity(e.bank(t0+day), "T1", "B1", "BG", secAmt-1, closingOf()+120*day), "amount")
	e.fail(e.cc.RecordBidSecurity(e.bank(t0+day), "T1", "B1", "BG", secAmt, closingOf()+120*day-1), "validUntil")
	e.fail(e.cc.RecordBidSecurity(e.bank(t0+day), "T1", "B1", "", secAmt, closingOf()+120*day), "guaranteeRef")
	e.fail(e.cc.RecordBidSecurity(e.bank(openingOf()), "T1", "B1", "BG", secAmt, closingOf()+120*day), "opening")
	e.fail(e.cc.RecordBidSecurity(e.pe(t0+day), "T1", "B1", "BG", secAmt, closingOf()+120*day), "role")
	e.fail(e.cc.RecordBidSecurity(e.ctx(t0+day, RoleOracleBank, peMSP, "b", ""), "T1", "B1", "BG", secAmt, closingOf()+120*day), "MSP")
	e.fail(e.cc.RecordBidSecurity(e.bank(t0+day), "T1", "B7", "BG", secAmt, closingOf()+120*day), "not found")
	e.secure("T1", "B1")
	// replacing the commitment keeps the verified security
	e.bid("T1", "B1", 450)
	b, err := e.cc.GetBid(e.reader(t0), "T1", "B1")
	e.okQ(err)
	if !b.SecurityVerified || b.SecurityRef != "BG-B1" || b.Commitment != BidCommitment("T1", "B1", 450, e.salts["T1B1"]) {
		t.Fatalf("%+v", b)
	}
	// withdraw
	e.fail(e.cc.WithdrawBid(e.bidder(closingOf(), "B1"), "T1"), "closed")
	e.fail(e.cc.WithdrawBid(e.bidder(t0+day, "B2"), "T1"), "not registered")
	e.ok(e.cc.WithdrawBid(e.bidder(t0+3*day, "B1"), "T1"))
	e.fail(e.cc.WithdrawBid(e.bidder(t0+3*day, "B1"), "T1"), "COMMITTED")
	// a withdrawn bid is excluded from the seal
	e.close("T1")
	if e.tender("T1").Status != StFailed || !e.hasFlag("T1", FlagNoBids) {
		t.Fatalf("expected FAILED/NO_BIDS: %v", e.flags("T1"))
	}
}

func TestRevealMismatchMarksInvalidAndFlags(t *testing.T) {
	e := newEnv(t)
	e.toOpened("T1", []int64{900, 800})
	// B1 reveals a wrong price: no error, INVALID + flag
	st, err := e.cc.RevealBid(e.bidder(openAt()+1, "B1"), "T1", "B1", 1, e.salts["T1B1"])
	e.ok(err)
	if st != BsInvalid {
		t.Fatalf("status %s", st)
	}
	if !contains(e.flags("T1"), FlagCommitmentMismatch+":B1") {
		t.Fatalf("flags %v", e.flags("T1"))
	}
	b, _ := e.cc.GetBid(e.reader(t0), "T1", "B1")
	if b.Status != BsInvalid || b.Price != 0 {
		t.Fatalf("%+v", b)
	}
	// a TOC member may reveal on behalf of a bidder
	st, err = e.cc.RevealBid(e.toc(openAt()+1, 1), "T1", "B2", e.prices["T1B2"], e.salts["T1B2"])
	e.ok(err)
	if st != BsRevealed {
		t.Fatalf("status %s", st)
	}
	// outsiders cannot; revealed bids cannot be revealed again
	_, err = e.cc.RevealBid(e.bidder(openAt()+1, "B1"), "T1", "B2", 1, e.salts["T1B2"])
	e.fail(err, "only the bidder")
	_, err = e.cc.RevealBid(e.bidder(openAt()+1, "B2"), "T1", "B2", 800, e.salts["T1B2"])
	e.fail(err, "COMMITTED")
	_, err = e.cc.RevealBid(e.bidder(openAt()+1, "B2"), "T1", "B2", 800, "badsalt")
	e.fail(err, "salt")
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func TestRevealBeforeOpenedRejected(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	e.publish("T1", 1)
	e.bid("T1", "B1", 5)
	e.secure("T1", "B1")
	e.close("T1")
	_, err := e.cc.RevealBid(e.bidder(openingOf(), "B1"), "T1", "B1", 5, e.salts["T1B1"])
	e.fail(err, "OPENED")
}

func TestLateAmendmentRequiresExtensionAndFlags(t *testing.T) {
	e := newEnv(t)
	e.publish("T1", 1)
	// early amendment: no flag, no extension required beyond non-decreasing
	e.ok(e.cc.AmendTender(e.pe(t0+day), "T1", hx("doc2"), closingOf(), hx("why")))
	if len(e.flags("T1")) != 0 || e.tender("T1").Version != 2 {
		t.Fatalf("flags %v v%d", e.flags("T1"), e.tender("T1").Version)
	}
	late := closingOf() - 3*day
	e.fail(e.cc.AmendTender(e.pe(late), "T1", hx("doc3"), closingOf()+3*day, hx("why")), "extension")
	e.fail(e.cc.AmendTender(e.pe(late), "T1", hx("doc3"), closingOf()-1, hx("why")), "newClosingAt")
	e.fail(e.cc.AmendTender(e.pe(closingOf()), "T1", hx("doc3"), closingOf()+9*day, hx("why")), "closing")
	e.fail(e.cc.AmendTender(e.bidder(late, "B1"), "T1", hx("doc3"), closingOf()+9*day, hx("why")), "role")
	e.fail(e.cc.AmendTender(e.ctx(late, RolePEOfficial, "OtherPE", "p", ""), "T1", hx("doc3"), closingOf()+9*day, hx("why")), "MSP")
	e.ok(e.cc.AmendTender(e.pe(late), "T1", hx("doc3"), late+7*day, hx("why")))
	tn := e.tender("T1")
	delta := late + 7*day - (t0 + 30*day)
	if tn.ClosingAt != late+7*day || tn.OpeningAt != openingOf()+delta || tn.Version != 3 || len(tn.Amendments) != 2 || tn.DocHash != hx("doc3") {
		t.Fatalf("%+v", tn)
	}
	if !e.hasFlag("T1", FlagLateAmendment) {
		t.Fatal("LATE_AMENDMENT flag missing")
	}
}

func TestSingleBidAndBelowMinFlags(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	e.registerPE(peMSP)
	e.ok(e.cc.PublishTender(e.pe(t0), "T1", "x", "OTM", hx("d"), EstimateCommitment("T1", estimate, e.estSalt()), secAmt, 3, closingOf(), openingOf()))
	e.ok(e.cc.RegisterOpeningKey(e.registrar(t0), "T1", hx("k")))
	e.bid("T1", "B1", 10)
	e.close("T1")
	if e.stub.eventName != EvtTenderSealed {
		t.Fatal(e.stub.eventName)
	}
	if !e.hasFlag("T1", FlagSingleBid) || !e.hasFlag("T1", FlagBelowMinBidders) || e.tender("T1").Status != StClosed {
		t.Fatalf("flags %v status %s", e.flags("T1"), e.tender("T1").Status)
	}
	e.fail(e.cc.CloseTender(e.anyone(closeAt()), "T1"), "PUBLISHED")
}

func TestCloseBeforeDeadlineRejected(t *testing.T) {
	e := newEnv(t)
	e.publish("T1", 1)
	e.fail(e.cc.CloseTender(e.anyone(closingOf()-1), "T1"), "closingAt")
}

func TestZeroBidsFailsTender(t *testing.T) {
	e := newEnv(t)
	e.publish("T1", 1)
	e.close("T1")
	if e.tender("T1").Status != StFailed || !e.hasFlag("T1", FlagNoBids) {
		t.Fatal("expected FAILED + NO_BIDS")
	}
	s, err := e.cc.GetSeal(e.anyone(t0), "T1")
	e.okQ(err)
	if s.Count != 0 || s.Root != "" {
		t.Fatalf("%+v", s)
	}
}

func TestOpeningNeedsThreeDistinctMembers(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	e.publish("T1", 1)
	e.bid("T1", "B1", 1)
	e.close("T1")
	e.fail(e.cc.ApproveOpening(e.toc(openAt()-1, 1), "T1"), "openingAt")
	e.ok(e.cc.ApproveOpening(e.toc(openAt(), 1), "T1"))
	e.fail(e.cc.ApproveOpening(e.toc(openAt(), 1), "T1"), "already")
	e.ok(e.cc.ApproveOpening(e.toc(openAt(), 2), "T1"))
	if e.tender("T1").Status != StClosed {
		t.Fatal("opened with only 2 approvals")
	}
	e.fail(e.cc.ApproveOpening(e.pe(openingOf()), "T1"), "role")
	e.ok(e.cc.ApproveOpening(e.toc(openAt(), 3), "T1"))
	tn := e.tender("T1")
	if tn.Status != StOpened || !reflect.DeepEqual(tn.OpeningApprovals, []string{"toc1", "toc2", "toc3"}) {
		t.Fatalf("%+v", tn)
	}
	e.fail(e.cc.ApproveOpening(e.toc(openAt(), 4), "T1"), "CLOSED")
}

func TestComplaintBlocksAwardAndStandstill(t *testing.T) {
	e := newEnv(t)
	e.toEvaluated("T1", []int64{900000, 950000})
	evalT := openAt() + 2
	// cannot propose award with the wrong role / MSP
	e.fail(e.cc.ApproveAward(e.pe(evalT), "T1"), "role")
	e.fail(e.cc.ApproveAward(e.ctx(evalT, RoleHOPE, "OtherPE", "h", ""), "T1"), "MSP")
	e.ok(e.cc.ApproveAward(e.hope(evalT), "T1"))
	end := e.standstillEnd("T1")
	// before standstill end
	e.fail(e.cc.FinalizeAward(e.anyone(end-1), "T1"), "standstill")
	// complaints: only bidders with a bid, within standstill, valid hash
	e.register("B9")
	e.fail(e.cc.FileComplaint(e.bidder(evalT+1, "B9"), "T1", "C1", hx("g")), "no bid")
	e.fail(e.cc.FileComplaint(e.bidder(end, "B2"), "T1", "C1", hx("g")), "standstill")
	e.fail(e.cc.FileComplaint(e.bidder(evalT+1, "B2"), "T1", "C1", "bad"), "groundsHash")
	e.fail(e.cc.FileComplaint(e.pe(evalT+1), "T1", "C1", hx("g")), "role")
	e.ok(e.cc.FileComplaint(e.bidder(evalT+1, "B2"), "T1", "C1", hx("g")))
	e.fail(e.cc.FileComplaint(e.bidder(evalT+1, "B2"), "T1", "C1", hx("g")), "exists")
	e.ok(e.cc.FileComplaint(e.bidder(evalT+2, "B1"), "T1", "C2", hx("g2")))
	tn := e.tender("T1")
	if tn.Status != StUnderReview || tn.OpenComplaints != 2 {
		t.Fatalf("%+v", tn)
	}
	// complaint blocks FinalizeAward even after the standstill period
	e.fail(e.cc.FinalizeAward(e.anyone(end+day), "T1"), "AWARD_PROPOSED")
	// resolve: validations
	e.fail(e.cc.ResolveComplaint(e.pe(end), "T1", "C1", DecisionDismissed, hx("d")), "role")
	e.fail(e.cc.ResolveComplaint(e.panel(end), "T1", "C1", "MAYBE", hx("d")), "decision")
	e.fail(e.cc.ResolveComplaint(e.panel(end), "T1", "NOPE", DecisionDismissed, hx("d")), "not found")
	// dismiss both -> back to AWARD_PROPOSED with original standstill end
	e.ok(e.cc.ResolveComplaint(e.panel(end), "T1", "C1", DecisionDismissed, hx("d")))
	if e.tender("T1").Status != StUnderReview || e.tender("T1").OpenComplaints != 1 {
		t.Fatalf("%+v", e.tender("T1"))
	}
	e.ok(e.cc.ResolveComplaint(e.panel(end), "T1", "C2", DecisionDismissed, hx("d")))
	tn = e.tender("T1")
	if tn.Status != StAwardProposed || tn.StandstillEndsAt != end || tn.OpenComplaints != 0 {
		t.Fatalf("%+v", tn)
	}
	e.fail(e.cc.ResolveComplaint(e.panel(end), "T1", "C2", DecisionDismissed, hx("d")), "OPEN")
	e.ok(e.cc.FinalizeAward(e.anyone(end+SkewGrace), "T1"))
	if e.tender("T1").Status != StAwarded {
		t.Fatal("not awarded")
	}
}

func TestUpheldComplaintReturnsToOpened(t *testing.T) {
	e := newEnv(t)
	e.toEvaluated("T1", []int64{900000, 950000})
	evalT := openAt() + 2
	e.ok(e.cc.ApproveAward(e.hope(evalT), "T1"))
	e.ok(e.cc.FileComplaint(e.bidder(evalT+1, "B2"), "T1", "C1", hx("g")))
	e.ok(e.cc.FileComplaint(e.bidder(evalT+1, "B1"), "T1", "C2", hx("g")))
	e.ok(e.cc.ResolveComplaint(e.panel(evalT+2), "T1", "C1", DecisionUpheld, hx("d")))
	tn := e.tender("T1")
	if tn.Status != StOpened || tn.WinnerBidderID != "" || tn.WinningPrice != 0 || tn.StandstillEndsAt != 0 || tn.OpenComplaints != 0 {
		t.Fatalf("%+v", tn)
	}
	cs, err := e.cc.ListComplaints(e.anyone(t0), "T1")
	e.okQ(err)
	if len(cs) != 2 || cs[0].Status != CpUpheld || cs[1].Status != CpMoot {
		t.Fatalf("%+v", cs)
	}
	// re-evaluation excluding the original winner picks the other bidder
	e.ok(e.fe(e.tec(evalT+3), "T1", estimate, e.estSalt(), []string{"B1"}))
	tn = e.tender("T1")
	if tn.Status != StEvaluated || tn.WinnerBidderID != "B2" {
		t.Fatalf("%+v", tn)
	}
}

func TestWrongRoleAndMSPRejected(t *testing.T) {
	e := newEnv(t)
	e.toOpened("T1", []int64{900000})
	e.fail(e.fe(e.pe(openAt()+2), "T1", estimate, e.estSalt(), nil), "role")
	e.fail(e.fe(e.ctx(openAt()+2, RoleTECChair, "OtherPE", "t", ""), "T1", estimate, e.estSalt(), nil), "MSP")
	e.fail(e.cc.CloseTender(e.anyone(0), "NOPE"), "not found")
	// a cert with no role attribute at all
	nr := &fakeCtx{stub: e.stub, id: &fakeID{id: "x", msp: peMSP, attrs: map[string]string{}}}
	e.fail(e.cc.PublishTender(nr, "T9", "x", "OTM", hx("d"), hx("e"), 1, 1, closingOf(), openingOf()), "role")
}

func TestDeterministicTieBreak(t *testing.T) {
	e := newEnv(t)
	e.register("B1", "B2", "B3")
	e.publish("T1", 1)
	// same price; B3 submits first, then B1, B2 at the same later second
	submit := func(ts int64, b string) {
		e.salts["T1"+b] = hx("s" + b)
		e.prices["T1"+b] = 700000
		e.ok(e.cc.SubmitBid(e.bidder(ts, b), "T1", BidCommitment("T1", b, 700000, e.salts["T1"+b]), "cid"))
		e.secure("T1", b)
	}
	submit(t0+day, "B3")
	submit(t0+2*day, "B2")
	submit(t0+2*day, "B1")
	e.close("T1")
	e.open("T1")
	for _, b := range []string{"B1", "B2", "B3"} {
		e.reveal("T1", b)
	}
	e.ok(e.evaluate("T1", nil))
	if w := e.tender("T1").WinnerBidderID; w != "B3" {
		t.Fatalf("earliest submission should win, got %s", w)
	}
	// identical price and time: lexicographic bidderID
	e2 := newEnv(t)
	e2.register("B1", "B2")
	e2.publish("T1", 1)
	for _, b := range []string{"B2", "B1"} {
		e2.salts["T1"+b] = hx("s" + b)
		e2.prices["T1"+b] = 5
		e2.ok(e2.cc.SubmitBid(e2.bidder(t0+day, b), "T1", BidCommitment("T1", b, 5, e2.salts["T1"+b]), "c"))
		e2.secure("T1", b)
	}
	e2.close("T1")
	e2.open("T1")
	e2.reveal("T1", "B1")
	e2.reveal("T1", "B2")
	e2.ok(e2.evaluate("T1", nil))
	if w := e2.tender("T1").WinnerBidderID; w != "B1" {
		t.Fatalf("lexicographic tie-break, got %s", w)
	}
}

func TestEstimateMismatchRejected(t *testing.T) {
	e := newEnv(t)
	e.toOpened("T1", []int64{900000})
	e.reveal("T1", "B1")
	e.fail(e.fe(e.tec(openAt()+2), "T1", estimate+1, e.estSalt(), nil), "estimate commitment")
	e.fail(e.fe(e.tec(openAt()+2), "T1", estimate, "bad", nil), "estimateSalt")
	e.fail(e.fe(e.tec(openAt()+2), "T1", 0, e.estSalt(), nil), "officialEstimate")
	if e.tender("T1").Status != StOpened {
		t.Fatal("status changed on rejected evaluation")
	}
}

func TestPriceFlags(t *testing.T) {
	// abnormally low: < 80% of estimate (1,000,000); cluster: 3 prices within 1%
	e := newEnv(t)
	e.toEvaluated("T1", []int64{700000, 700100, 700200})
	if !e.hasFlag("T1", FlagAbnormallyLow) || !e.hasFlag("T1", FlagPriceCluster) || e.hasFlag("T1", FlagAboveEstimate) {
		t.Fatalf("flags %v", e.flags("T1"))
	}
	// exactly 80% is not abnormally low; exactly 110% is not above estimate
	e2 := newEnv(t)
	e2.toEvaluated("T1", []int64{800000})
	if !reflect.DeepEqual(e2.flags("T1"), []string{"SINGLE_BID:T1"}) { // only the single-bid flag
		t.Fatalf("flags %v", e2.flags("T1"))
	}
	e3 := newEnv(t)
	e3.toEvaluated("T1", []int64{1100000})
	if !reflect.DeepEqual(e3.flags("T1"), []string{"SINGLE_BID:T1"}) {
		t.Fatalf("flags %v", e3.flags("T1"))
	}
	e4 := newEnv(t)
	e4.toEvaluated("T1", []int64{1100001, 1200000})
	if !e4.hasFlag("T1", FlagAboveEstimate) || e4.hasFlag("T1", FlagPriceCluster) {
		t.Fatalf("flags %v", e4.flags("T1"))
	}
	// two bidders only: never a cluster, even with equal prices
	e5 := newEnv(t)
	e5.toEvaluated("T1", []int64{900000, 900000})
	if e5.hasFlag("T1", FlagPriceCluster) {
		t.Fatal("cluster flagged with only two candidates")
	}
}

func TestEvaluationExclusionsAndNotRevealed(t *testing.T) {
	e := newEnv(t)
	ids := e.toOpened("T1", []int64{900000, 800000, 700000})
	_ = ids
	e.reveal("T1", "B1")
	e.reveal("T1", "B2")
	// B3 never reveals: too early to finalize
	e.fail(e.evaluate("T1", nil), "reveal window")
	// B2 gets debarred meanwhile; B1 declared non-responsive by name -> none left after window
	e.ok(e.cc.DebarBidder(e.registrar(openAt()+day), "B2", openingOf()+RevealWindow+SkewGrace+30*day, "ORD"))
	later := openingOf() + RevealWindow + SkewGrace
	e.ok(e.fe(e.tec(later), "T1", estimate, e.estSalt(), []string{"B1", "B1"}))
	tn := e.tender("T1")
	if tn.Status != StFailed || !e.hasFlag("T1", FlagNoResponsiveBid) || !e.hasFlag("T1", FlagNotRevealed) || !e.hasFlag("T1", FlagDebarredExcluded) {
		t.Fatalf("%s %v", tn.Status, e.flags("T1"))
	}
	if !reflect.DeepEqual(tn.NonResponsive, []string{"B1"}) {
		t.Fatalf("nonResponsive %v", tn.NonResponsive)
	}
	b3, _ := e.cc.GetBid(e.reader(t0), "T1", "B3")
	if b3.Status != BsInvalid {
		t.Fatal("unrevealed bid must be INVALID")
	}
}

func TestBidWithoutSecurityIsNotResponsive(t *testing.T) {
	e := newEnv(t)
	e.register("B1", "B2")
	e.publish("T1", 1)
	e.bid("T1", "B1", 100) // cheaper but no security
	e.bid("T1", "B2", 200)
	e.secure("T1", "B2")
	e.close("T1")
	e.open("T1")
	e.reveal("T1", "B1")
	e.reveal("T1", "B2")
	e.ok(e.evaluate("T1", nil))
	if e.tender("T1").WinnerBidderID != "B2" {
		t.Fatal("bid without verified security must not win")
	}
}

func TestInclusionProofsThroughChaincode(t *testing.T) {
	for _, n := range []int{1, 2, 3, 4, 5} {
		e := newEnv(t)
		var ids []string
		for i := 1; i <= n; i++ {
			ids = append(ids, fmt.Sprintf("B%d", i))
		}
		e.register(ids...)
		e.publish("T1", 1)
		var cs []string
		for _, b := range ids {
			e.bid("T1", b, 1000)
			cs = append(cs, BidCommitment("T1", b, 1000, e.salts["T1"+b]))
		}
		e.close("T1")
		seal, err := e.cc.GetSeal(e.anyone(t0), "T1")
		e.okQ(err)
		root, _ := MerkleRoot(cs)
		if seal.Root != root || seal.Count != n || !sortedStrings(seal.Leaves) {
			t.Fatalf("seal %+v", seal)
		}
		for _, c := range cs {
			p, err := e.cc.GetInclusionProof(e.anyone(t0), "T1", c)
			e.okQ(err)
			raw, _ := json.Marshal(p)
			ok, err := e.cc.VerifyInclusion(e.anyone(t0), "T1", c, string(raw))
			e.okQ(err)
			if !ok {
				t.Fatalf("n=%d valid proof rejected", n)
			}
			// proof for a different (tampered) commitment must fail
			ok, _ = e.cc.VerifyInclusion(e.anyone(t0), "T1", hx("forged"), string(raw))
			if ok {
				t.Fatal("forged commitment accepted")
			}
			// forged root inside the proof JSON must not matter: stored root is used
			p.Root = hx("other")
			raw, _ = json.Marshal(p)
			ok, _ = e.cc.VerifyInclusion(e.anyone(t0), "T1", c, string(raw))
			if !ok {
				t.Fatal("proof verification must use the stored seal root")
			}
		}
		_, err = e.cc.GetInclusionProof(e.anyone(t0), "T1", hx("not-in-seal"))
		e.fail(err, "not in")
		ok, _ := e.cc.VerifyInclusion(e.anyone(t0), "T1", cs[0], "{not json")
		if ok {
			t.Fatal("malformed proof accepted")
		}
		_, err = e.cc.VerifyInclusion(e.anyone(t0), "NOPE", cs[0], "{}")
		e.fail(err, "seal")
	}
}

func sortedStrings(s []string) bool {
	for i := 1; i < len(s); i++ {
		if s[i-1] > s[i] {
			return false
		}
	}
	return true
}

func TestListBidsSortedAndQueries(t *testing.T) {
	e := newEnv(t)
	e.register("B3", "B1", "B2")
	e.publish("T1", 1)
	for _, b := range []string{"B3", "B1", "B2"} {
		e.bid("T1", b, 10)
	}
	bs, err := e.cc.ListBids(e.reader(t0), "T1")
	e.okQ(err)
	if len(bs) != 3 || bs[0].BidderID != "B1" || bs[1].BidderID != "B2" || bs[2].BidderID != "B3" {
		t.Fatalf("%+v", bs)
	}
	if bs[0].Price != 0 {
		t.Fatal("price must not be visible before reveal")
	}
	_, err = e.cc.GetBid(e.reader(t0), "T1", "B9")
	e.fail(err, "not found")
	_, err = e.cc.GetTender(e.anyone(t0), "NOPE")
	e.fail(err, "not found")
	_, err = e.cc.GetSeal(e.anyone(t0), "T1")
	e.fail(err, "not found")
	_, err = e.cc.GetMilestone(e.anyone(t0), "T1", 1)
	e.fail(err, "not found")
}

func TestFlowGuards(t *testing.T) {
	e := newEnv(t)
	e.toEvaluated("T1", []int64{900000})
	e.fail(e.cc.FinalizeAward(e.anyone(t0+400*day), "T1"), "AWARD_PROPOSED")
	e.fail(e.cc.FileComplaint(e.bidder(openAt()+3, "B1"), "T1", "C1", hx("g")), "AWARD_PROPOSED")
	e.fail(e.cc.RecordPerformanceSecurity(e.bank(openAt()+3), "T1", "P", 1), "AWARDED")
	e.fail(e.evaluate("T1", nil), "OPENED")
}

func TestPerformanceSecurityAndLapse(t *testing.T) {
	e := newEnv(t)
	e.toEvaluated("T1", []int64{900000})
	at := openAt() + 2
	e.ok(e.cc.ApproveAward(e.hope(at), "T1"))
	end := e.standstillEnd("T1") + SkewGrace
	e.ok(e.cc.FinalizeAward(e.anyone(end), "T1"))
	deadline := end + 28*day
	e.fail(e.cc.FlagAwardLapsed(e.anyone(deadline), "T1"), "deadline")
	e.fail(e.cc.FlagAwardLapsed(e.anyone(deadline+SkewGrace), "T1"), "deadline") // skew grace not over yet
	e.fail(e.cc.RecordPerformanceSecurity(e.bank(deadline+1), "T1", "PS", 100), "deadline")
	e.fail(e.cc.RecordPerformanceSecurity(e.bank(deadline), "T1", "", 100), "ref")
	e.fail(e.cc.RecordPerformanceSecurity(e.pe(deadline), "T1", "PS", 100), "role")
	e.ok(e.cc.FlagAwardLapsed(e.anyone(deadline+SkewGrace+1), "T1"))
	if !e.hasFlag("T1", FlagAwardLapsed) {
		t.Fatal("AWARD_LAPSED missing")
	}
	// idempotent: a second call succeeds without a new event
	if err := e.cc.FlagAwardLapsed(e.anyone(deadline+SkewGrace+9), "T1"); err != nil || e.stub.events != 0 {
		t.Fatalf("second FlagAwardLapsed: err %v, events %d", err, e.stub.events)
	}
	e.ok(e.cc.RecordPerformanceSecurity(e.bank(deadline), "T1", "PS", 100)) // exactly at the deadline is on time
	if e.tender("T1").Status != StContracted {
		t.Fatal("not contracted")
	}
	e.fail(e.cc.FlagAwardLapsed(e.anyone(deadline+SkewGrace+1), "T1"), "AWARDED")
}

func TestMilestoneRulesAndLatePayment(t *testing.T) {
	e := newEnv(t)
	e.toEvaluated("T1", []int64{900000})
	e.ok(e.cc.ApproveAward(e.hope(openAt()+2), "T1"))
	end := e.standstillEnd("T1") + SkewGrace
	e.ok(e.cc.FinalizeAward(e.anyone(end), "T1"))
	eng := func(ts int64) *fakeCtx { return e.ctx(ts, RoleEngineer, peMSP, "eng1", "") }
	mon := func(ts int64) *fakeCtx { return e.ctx(ts, RoleMonitor, MSPCivil, "mon1", "") }
	e.fail(e.cc.ApproveMilestone(eng(end), "T1", 1, hx("ev")), "CONTRACTED")
	e.ok(e.cc.RecordPerformanceSecurity(e.bank(end), "T1", "PS", 100))
	e.fail(e.cc.ApproveMilestone(eng(end), "T1", 0, hx("ev")), "milestone")
	e.fail(e.cc.ApproveMilestone(eng(end), "T1", 2, hx("ev")), "outside the schedule")
	e.fail(e.cc.ApproveMilestone(eng(end), "T1", 1, "bad"), "evidenceHash")
	e.fail(e.cc.ApproveMilestone(e.bidder(end, "B1"), "T1", 1, hx("ev")), "role")
	// H2: an engineer of another org and a monitor of the wrong org are refused; PE_OFFICIAL no longer approves
	e.fail(e.cc.ApproveMilestone(e.ctx(end, RoleEngineer, "OtherPE", "p", ""), "T1", 1, hx("ev")), "MSP")
	e.fail(e.cc.ApproveMilestone(e.ctx(end, RoleMonitor, peMSP, "m", ""), "T1", 1, hx("ev")), "MSP")
	e.fail(e.cc.ApproveMilestone(e.pe(end), "T1", 1, hx("ev")), "may not approve")
	e.ok(e.cc.ApproveMilestone(eng(end), "T1", 1, hx("ev")))
	// the same role twice does not count as two approvals
	e.fail(e.cc.ApproveMilestone(eng(end+1), "T1", 1, hx("ev")), "already approved")
	e.fail(e.cc.ApproveMilestone(mon(end+1), "T1", 1, hx("other")), "evidence")
	e.fail(e.cc.RecordPayment(e.ctx(end, RoleOracleIBAS, MSPFinance, "f", ""), "T1", 1, "P"), "APPROVED")
	e.ok(e.cc.ApproveMilestone(mon(end+day), "T1", 1, hx("ev")))
	if e.stub.eventName != EvtPaymentRequested {
		t.Fatal(e.stub.eventName)
	}
	e.fail(e.cc.ApproveMilestone(mon(end), "T1", 1, hx("ev")), "PENDING")
	approvedAt := end + day
	e.fail(e.cc.RecordPayment(e.ctx(approvedAt, RoleOracleBank, MSPBank, "f", ""), "T1", 1, "P"), "role")
	e.fail(e.cc.RecordPayment(e.ctx(approvedAt, RoleOracleIBAS, MSPFinance, "f", ""), "T1", 1, ""), "paymentRef")
	e.fail(e.cc.RecordPayment(e.ctx(approvedAt, RoleOracleIBAS, MSPFinance, "f", ""), "T1", 2, "P"), "outside the schedule")
	e.ok(e.cc.RecordPayment(e.ctx(approvedAt+30*day+1, RoleOracleIBAS, MSPFinance, "f", ""), "T1", 1, "P1"))
	if !e.hasFlag("T1", FlagLatePayment) {
		t.Fatal("LATE_PAYMENT missing")
	}
	if m, err := e.cc.GetMilestone(e.anyone(t0), "T1", 1); err != nil || m.Amount != 900000 {
		t.Fatalf("scheduled amount not stored: %+v %v", m, err)
	}
	e.fail(e.cc.RecordPayment(e.ctx(approvedAt, RoleOracleIBAS, MSPFinance, "f", ""), "T1", 1, "P2"), "APPROVED")
}

func TestContractRegistersWithContractAPI(t *testing.T) {
	cc, err := contractapi.NewChaincode(&ProcureContract{})
	if err != nil {
		t.Fatalf("contract metadata invalid: %v", err)
	}
	if cc == nil {
		t.Fatal("nil chaincode")
	}
}

func TestTOCRevealWithWrongPriceErrorsAndKeepsBidCommitted(t *testing.T) {
	e := newEnv(t)
	e.toOpened("T1", []int64{900})
	_, err := e.cc.RevealBid(e.toc(openAt()+1, 1), "T1", "B1", 1, e.salts["T1B1"])
	e.fail(err, "mismatch")
	b, _ := e.cc.GetBid(e.reader(t0), "T1", "B1")
	if b.Status != BsCommitted || e.hasFlag("T1", FlagCommitmentMismatch) {
		t.Fatalf("TOC mismatch must not invalidate: %+v %v", b, e.flags("T1"))
	}
}

func TestFailedTxLeavesNoWrites(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	before := len(e.stub.state)
	e.fail(e.cc.RegisterBidder(e.registrar(t0), "B1", hx("r"), hx("c")), "already")
	if len(e.stub.state) != before || len(e.stub.pending) != 0 {
		t.Fatal("failed tx leaked writes")
	}
}

func TestAmendClearsExpiredBidSecurity(t *testing.T) {
	e := newEnv(t)
	e.register("B1", "B2")
	e.publish("T1", 1)
	e.bid("T1", "B1", 10)
	e.bid("T1", "B2", 20)
	e.ok(e.cc.RecordBidSecurity(e.bank(t0+day), "T1", "B1", "BG1", secAmt, closingOf()+120*day))
	e.ok(e.cc.RecordBidSecurity(e.bank(t0+day), "T1", "B2", "BG2", secAmt, closingOf()+130*day))
	e.ok(e.cc.AmendTender(e.pe(t0+2*day), "T1", hx("d2"), closingOf()+5*day, hx("why")))
	b1, _ := e.cc.GetBid(e.reader(t0), "T1", "B1")
	b2, _ := e.cc.GetBid(e.reader(t0), "T1", "B2")
	if b1.SecurityVerified || !b2.SecurityVerified {
		t.Fatalf("B1 verified=%v (want false), B2 verified=%v (want true)", b1.SecurityVerified, b2.SecurityVerified)
	}
	// extension of zero keeps security
	e.ok(e.cc.AmendTender(e.pe(t0+3*day), "T1", hx("d3"), closingOf()+5*day, hx("why")))
	b2, _ = e.cc.GetBid(e.reader(t0), "T1", "B2")
	if !b2.SecurityVerified {
		t.Fatal("security cleared without a deadline change")
	}
}

func TestDebarCannotShortenActiveDebarment(t *testing.T) {
	e := newEnv(t)
	e.register("B1")
	e.ok(e.cc.DebarBidder(e.registrar(t0), "B1", t0+10*day, "O1"))
	e.fail(e.cc.DebarBidder(e.registrar(t0+day), "B1", t0+10*day, "O2"), "current debarment")
	e.fail(e.cc.DebarBidder(e.registrar(t0+day), "B1", t0+5*day, "O2"), "current debarment")
	e.ok(e.cc.DebarBidder(e.registrar(t0+day), "B1", t0+11*day, "O3"))
	// after it lapsed, a shorter new order is fine
	e.ok(e.cc.DebarBidder(e.registrar(t0+20*day), "B1", t0+21*day, "O4"))
}

func TestEvaluationPropagatesBidderLoadErrors(t *testing.T) {
	e := newEnv(t)
	e.toOpened("T1", []int64{900000})
	e.reveal("T1", "B1")
	k, _ := e.stub.CreateCompositeKey("BIDDER", []string{"B1"})
	e.stub.state[k] = []byte("{corrupt")
	e.fail(e.evaluate("T1", nil), "invalid")
	// a missing bidder record is still just skipped (no candidate)
	delete(e.stub.state, k)
	e.ok(e.evaluate("T1", nil))
	if e.tender("T1").Status != StFailed {
		t.Fatal("expected FAILED with unknown bidder")
	}
}

// invokeStub lets the contractapi dispatcher call a function against the in-memory state.
type invokeStub struct {
	*fakeStub
	fn   string
	args []string
}

func (s *invokeStub) GetFunctionAndParameters() (string, []string) { return s.fn, s.args }

// GetCreator returns a serialized identity with a throwaway self-signed certificate (cid.New parses it).
func (s *invokeStub) GetCreator() ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "u"}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	return proto.Marshal(&mspproto.SerializedIdentity{Mspid: MSPBPPA, IdBytes: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})})
}

// A real peer validates every return value against the schema contractapi derives from the Go type, and the
// unit tests call the methods directly, so they never saw a `json:"-"` field being demanded as "required"
// (live smoke test: GetTender failed with "Cycle is required").
func TestGetTenderReturnValueMatchesContractSchema(t *testing.T) {
	e := newEnv(t)
	e.publish("T1", 1)
	cc, err := contractapi.NewChaincode(&ProcureContract{})
	if err != nil {
		t.Fatal(err)
	}
	resp := cc.Invoke(&invokeStub{fakeStub: e.stub, fn: "GetTender", args: []string{"T1"}})
	if resp.Status != 200 {
		t.Fatalf("GetTender through the contractapi dispatcher: status %d %s", resp.Status, resp.Message)
	}
	var got map[string]any
	if err := json.Unmarshal(resp.Payload, &got); err != nil || got["tenderID"] != "T1" {
		t.Fatalf("bad payload %s: %v", resp.Payload, err)
	}
}
