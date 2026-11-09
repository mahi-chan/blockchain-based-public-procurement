//go:build integration

package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"pcbd/internal/fabric"
	"pcbd/internal/ipfs"
	"pcbd/internal/opening"
	"pcbd/internal/sealed"
)

const (
	closeShort = 7*day + 40 // a tender nobody bids on
	closeBids  = 7*day + 70 // room for a few sequential bids before closing
)

// scenarios runs the end-to-end scenario tests on the live network after the demo (the demo leaves LGED on the
// procuring-entity allow-list and B001-B005 registered). The tests are parallel, each on its own tender; B005 is
// reserved for TestDebarredExcluded until the serial phase, which runs after them (it debars and re-certifies B005).
func scenarios(t *testing.T, root string) {
	e := newEnv(t, root)
	e.tx(t, "bppa/registrar1", "RegisterProcuringEntity", "LGEDMSP") // idempotent
	for n := 1; n <= 5; n++ {                                        // a no-op after the demo; lets the scenarios run on a bare network (PCBD_E2E_REUSE=1)
		b := strconv.Itoa(n)
		der := sha256.Sum256(e.as(t, "bppa/bidder"+b).Identity().Cert.Raw)
		if _, err := e.as(t, "bppa/registrar1").SubmitIdempotent("RegisterBidder", "B00"+b, sha("REG-B00"+b), hex.EncodeToString(der[:])); err != nil && !strings.Contains(fabric.ErrorMessage(err), "already registered") {
			t.Fatalf("RegisterBidder B00%s: %s", b, fabric.ErrorMessage(err))
		}
	}
	cases := []struct {
		name string
		fn   func(*testing.T, *env)
	}{
		{"LifecycleToPaid", testLifecycleToPaid},
		{"NoBidsFails", testNoBidsFails},
		{"SingleBidFlags", testSingleBidFlags},
		{"LateAmendment", testLateAmendment},
		{"CommitmentMismatchAndNotRevealed", testMismatchAndNotRevealed},
		{"DebarredExcluded", testDebarredExcluded},
		{"NoResponsiveBid", testNoResponsiveBid},
		{"PriceFlags", testPriceFlags},
		{"ComplaintDismissed", func(t *testing.T, e *env) { complaint(t, e, "DISMISSED") }},
		{"ComplaintUpheld", func(t *testing.T, e *env) { complaint(t, e, "UPHELD") }},
		{"ComplaintOverdue", testComplaintOverdue},
		{"AwardLapsed", testAwardLapsed},
		{"LatePayment", testLatePayment},
		{"ExpireTender", testExpireTender},
		{"WrongRolesRejected", testWrongRoles},
		{"DeadlineEdges", testDeadlineEdges},
		{"KeyLevelPolicyEnforced", testKeyLevelPolicy},
		{"DefaultPolicyEnforced", testDefaultPolicy},
		{"ThresholdOpening", testThresholdOpening},
	}
	t.Run("scenarios", func(t *testing.T) { // returns when every parallel subtest is done
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				c.fn(t, e)
			})
		}
	})
	t.Run("BidderCertFingerprint", func(t *testing.T) { testCertFingerprint(t, e) })
	t.Run("ConcurrentBiddersOneTender", func(t *testing.T) { testConcurrentBidders(t, e) })
}

func testLifecycleToPaid(t *testing.T, e *env) {
	td := e.publish(t, "life", 3, 1000000, closeBids)
	bs := threeBidders()
	e.placeBids(t, td, bs...)

	// confidentiality before OPENED: a non-oversight identity sees counts only
	_, err := e.query(t, "civil/public", "GetBid", td.id, "B001")
	mustFail(t, err, "confidential until it is opened", "GetBid by civil/public")
	out, err := e.query(t, "civil/public", "ListBids", td.id)
	if err != nil {
		t.Fatal(fabric.ErrorMessage(err))
	}
	var listed []bidView
	if err := json.Unmarshal(out, &listed); err != nil || len(listed) != 3 {
		t.Fatalf("redacted ListBids: %v, %d entries (want 3): %s", err, len(listed), out)
	}
	for _, b := range listed {
		if b.BidderID != "" {
			t.Fatalf("ListBids leaks a bidder ID before OPENED: %s", out)
		}
	}
	e.waitBid(t, td.id, "B001", "COMMITTED") // an oversight identity (CAG) can read it
	// a commitment already used by another bidder is refused (BIDCOMMIT index)
	e.txFail(t, "already used", "bppa/bidder4", "SubmitBid", td.id, bs[0].commit, "ipfs://e2e/dup")

	e.closeTender(t, td)
	out, err = e.query(t, "civil/public", "GetSeal", td.id)
	if err != nil {
		t.Fatal(fabric.ErrorMessage(err))
	}
	var seal struct{ Count int }
	if err := json.Unmarshal(out, &seal); err != nil || seal.Count != 3 {
		t.Fatalf("seal count: %v %s", err, out)
	}
	for _, b := range bs {
		proof, err := e.query(t, "civil/public", "GetInclusionProof", td.id, b.commit)
		if err != nil {
			t.Fatal(fabric.ErrorMessage(err))
		}
		ok, err := e.query(t, "civil/public", "VerifyInclusion", td.id, b.commit, string(proof))
		if err != nil || string(ok) != "true" {
			t.Fatalf("VerifyInclusion for %s: %v %s", b.id, err, ok)
		}
	}

	e.open(t, td)
	e.reveals(t, td, bs...)
	// the schedule is fixed at evaluation: 500000 + 400000 = the winning price 900000
	e.evaluate(t, td, 500000, 400000)
	e.waitTender(t, td.id, "EVALUATED")
	e.tx(t, "lged/hope1", "ApproveAward", td.id)
	v := e.waitTender(t, td.id, "AWARD_PROPOSED")
	if v.WinnerBidderID != "B001" || v.WinningPrice != 900000 {
		t.Fatalf("winner %s at %d, want B001 at 900000", v.WinnerBidderID, v.WinningPrice)
	}
	waitPast(v.StandstillEndsAt)
	e.tx(t, "civil/public", "FinalizeAward", td.id)
	e.waitTender(t, td.id, "AWARDED")
	if err := e.perfSecurity(t, td, "PS-"+td.id); err != nil {
		t.Fatalf("RecordPerformanceSecurity: %s", fabric.ErrorMessage(err))
	}
	e.waitTender(t, td.id, "CONTRACTED")

	// milestone 1: each approving role counts once; the engineer must belong to the PE, the monitor to CivilMSP
	ev := sha("evidence-" + td.id)
	e.tx(t, "lged/eng1", "ApproveMilestone", td.id, "1", ev)
	e.txFail(t, "already approved", "lged/eng1", "ApproveMilestone", td.id, "1", ev)
	e.txFail(t, "outside the schedule", "lged/eng1", "ApproveMilestone", td.id, "3", ev)
	e.txFail(t, "APPROVED required", "finance/ibas1", "RecordPayment", td.id, "1", "REF-EARLY")
	e.tx(t, "civil/monitor1", "ApproveMilestone", td.id, "1", ev)
	e.waitMilestone(t, td.id, 1, "APPROVED")
	e.txFail(t, "outside the schedule", "finance/ibas1", "RecordPayment", td.id, "3", "REF-X")
	e.pay(t, td, 1)
	e.waitMilestone(t, td.id, 1, "PAID")
	out, _ = e.query(t, "civil/public", "GetMilestone", td.id, "1")
	var m struct{ Amount int64 }
	if err := json.Unmarshal(out, &m); err != nil || m.Amount != 500000 {
		t.Fatalf("paid amount: %v %s (want the scheduled 500000)", err, out)
	}
	if fl := e.flags(t, td.id); len(fl) != 0 {
		t.Fatalf("a clean tender has flags: %v", fl)
	}
}

func testNoBidsFails(t *testing.T, e *env) {
	td := e.publish(t, "nobids", 3, 1000000, closeShort)
	e.closeTender(t, td)
	e.waitTender(t, td.id, "FAILED")
	e.waitFlag(t, td.id, "NO_BIDS", "")
}

func testSingleBidFlags(t *testing.T, e *env) {
	td := e.publish(t, "single", 3, 1000000, closeBids)
	e.placeBids(t, td, newBidr("bppa/bidder1", 950000, true, true))
	e.closeTender(t, td)
	e.waitTender(t, td.id, "CLOSED")
	e.waitFlag(t, td.id, "SINGLE_BID", "")
	e.waitFlag(t, td.id, "BELOW_MIN_BIDDERS", "")
}

func testLateAmendment(t *testing.T, e *env) {
	td := e.publish(t, "amend", 3, 1000000, 11*day)
	waitUntil(td.closing - 6*day) // now the amendment falls inside the 7-day window
	reason := sha("reason")
	e.txFail(t, "extension", "lged/pe1", "AmendTender", td.id, sha("doc2-"+td.id), strconv.FormatInt(time.Now().Unix()+6*day, 10), reason)
	e.tx(t, "lged/pe1", "AmendTender", td.id, sha("doc2-"+td.id), strconv.FormatInt(time.Now().Unix()+8*day, 10), reason)
	e.waitFlag(t, td.id, "LATE_AMENDMENT", "")
	if v := e.tender(t, td.id); v.Version != 2 {
		t.Fatalf("version %d after one amendment, want 2", v.Version)
	}
}

// B1 reveals a wrong price (INVALID, no error), B2 never reveals; the reveal window (180 s in the demo build) then
// lapses and the evaluation marks it NOT_REVEALED. Nobody is left to win.
func testMismatchAndNotRevealed(t *testing.T, e *env) {
	td := e.publish(t, "mismatch", 2, 1000000, closeBids)
	b1, b2 := newBidr("bppa/bidder1", 950000, true, false), newBidr("bppa/bidder2", 1000000, true, false)
	e.placeBids(t, td, b1, b2)
	e.closeTender(t, td)
	e.open(t, td)
	if got := e.tx(t, b1.user, "RevealBid", td.id, b1.id, "950001", b1.salt); got != "INVALID" {
		t.Fatalf("reveal with a wrong price returned %q, want INVALID", got)
	}
	e.waitBid(t, td.id, "B001", "INVALID")
	e.waitFlag(t, td.id, "COMMITMENT_MISMATCH", "B001")
	e.txFail(t, "reveal window still open", "lged/tec1", "FinalizeEvaluation", td.id, strconv.FormatInt(td.est, 10), td.salt, "[]", "[]") // B2 still COMMITTED inside the window
	waitPast(td.opening + revealWindow)
	e.evaluate(t, td)
	e.waitBid(t, td.id, "B002", "INVALID")
	e.waitFlag(t, td.id, "NOT_REVEALED", "B002")
	e.waitTender(t, td.id, "FAILED")
	e.waitFlag(t, td.id, "NO_RESPONSIVE_BID", "")
}

// B005 would win, then the registrar debars it before the evaluation. B005 is used by no other parallel test and the
// debarment is short, so the serial phase can use it again.
func testDebarredExcluded(t *testing.T, e *env) {
	td := e.publish(t, "debar", 2, 1000000, closeBids)
	b5, b4 := newBidr("bppa/bidder5", 850000, true, true), newBidr("bppa/bidder4", 950000, true, true)
	e.placeBids(t, td, b5, b4)
	e.closeTender(t, td)
	e.open(t, td)
	e.reveals(t, td, b5, b4)
	e.tx(t, "bppa/registrar1", "DebarBidder", "B005", strconv.FormatInt(time.Now().Unix()+90, 10), "ORDER-"+td.id)
	e.evaluate(t, td, 950000)
	e.waitFlag(t, td.id, "DEBARRED_EXCLUDED", "B005")
	v := e.waitTender(t, td.id, "EVALUATED")
	if v.WinnerBidderID != "B004" {
		t.Fatalf("winner %s, want B004 (B005 is debarred)", v.WinnerBidderID)
	}
}

func testNoResponsiveBid(t *testing.T, e *env) {
	td := e.publish(t, "noresp", 2, 1000000, closeBids)
	bs := []*bidr{newBidr("bppa/bidder1", 950000, false, true), newBidr("bppa/bidder2", 1000000, false, true)} // no bid security
	e.placeBids(t, td, bs...)
	e.closeTender(t, td)
	e.open(t, td)
	e.reveals(t, td, bs...)
	e.evaluate(t, td)
	e.waitTender(t, td.id, "FAILED")
	e.waitFlag(t, td.id, "NO_RESPONSIVE_BID", "")
}

func testPriceFlags(t *testing.T, e *env) {
	cases := []struct {
		name, flag string
		est        int64
		prices     []int64
	}{
		{"low", "ABNORMALLY_LOW", 1000000, []int64{700000, 1000000}},
		{"high", "ABOVE_ESTIMATE", 1000000, []int64{1150000}},
		{"cluster", "PRICE_CLUSTER", 1000000, []int64{1000000, 1004000, 1009000}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			td := e.publish(t, "price"+c.name, 1, c.est, closeBids)
			var bs []*bidr
			for i, p := range c.prices {
				bs = append(bs, newBidr("bppa/bidder"+strconv.Itoa(i+1), p, true, true))
			}
			e.placeBids(t, td, bs...)
			e.closeTender(t, td)
			e.open(t, td)
			e.reveals(t, td, bs...)
			e.evaluate(t, td, c.prices[0]) // lowest price listed first in every case
			e.waitFlag(t, td.id, c.flag, "")
		})
	}
}

// complaint: a bidder complains during the standstill; the award cannot be finalised while it is OPEN. DISMISSED
// returns the tender to AWARD_PROPOSED (and it can then be awarded); UPHELD reopens the evaluation.
func complaint(t *testing.T, e *env, decision string) {
	td := e.publish(t, "compl"+decision[:2], 2, 1000000, closeBids)
	v := e.toProposed(t, td, []int64{900000}, newBidr("bppa/bidder1", 900000, true, true), newBidr("bppa/bidder2", 1000000, true, true))
	e.tx(t, "bppa/bidder2", "FileComplaint", td.id, "C1", sha("grounds"))
	e.waitTender(t, td.id, "UNDER_REVIEW")
	e.txFail(t, "UNDER_REVIEW", "civil/public", "FinalizeAward", td.id)
	e.tx(t, "bppa/panel1", "ResolveComplaint", td.id, "C1", decision, sha("decision"))
	if decision == "UPHELD" {
		if got := e.waitTender(t, td.id, "OPENED"); got.WinnerBidderID != "" {
			t.Fatalf("upheld complaint left winner %q", got.WinnerBidderID)
		}
		return
	}
	e.waitTender(t, td.id, "AWARD_PROPOSED")
	waitPast(v.StandstillEndsAt)
	e.tx(t, "civil/public", "FinalizeAward", td.id)
	e.waitTender(t, td.id, "AWARDED")
}

func testComplaintOverdue(t *testing.T, e *env) {
	td := e.publish(t, "overdue", 2, 1000000, closeBids)
	e.toProposed(t, td, []int64{900000}, newBidr("bppa/bidder1", 900000, true, true), newBidr("bppa/bidder2", 1000000, true, true))
	e.tx(t, "bppa/bidder2", "FileComplaint", td.id, "C1", sha("grounds"))
	waitPast(time.Now().Unix() + 14*day) // the complaint was filed before now
	e.tx(t, "civil/public", "FlagComplaintOverdue", td.id, "C1")
	e.waitFlag(t, td.id, "COMPLAINT_OVERDUE", "C1")
}

func testAwardLapsed(t *testing.T, e *env) {
	td := e.publish(t, "lapsed", 2, 1000000, closeBids)
	v := e.toAwarded(t, td, []int64{900000}, newBidr("bppa/bidder1", 900000, true, true), newBidr("bppa/bidder2", 1000000, true, true))
	waitPast(v.AwardedAt + 28*day)
	err := e.perfSecurity(t, td, "PS-LATE")
	mustFail(t, err, "deadline passed", "late RecordPerformanceSecurity")
	e.tx(t, "civil/public", "FlagAwardLapsed", td.id)
	e.waitFlag(t, td.id, "AWARD_LAPSED", "B001")
}

func testLatePayment(t *testing.T, e *env) {
	td := e.publish(t, "latepay", 2, 1000000, closeBids)
	e.toContracted(t, td, []int64{900000}, newBidr("bppa/bidder1", 900000, true, true), newBidr("bppa/bidder2", 1000000, true, true))
	e.approveMilestone(t, td, 1)
	waitUntil(time.Now().Unix() + 30*day) // approved before now
	e.pay(t, td, 1)
	e.waitMilestone(t, td.id, 1, "PAID")
	e.waitFlag(t, td.id, "LATE_PAYMENT", "1")
}

func testExpireTender(t *testing.T, e *env) {
	td := e.publish(t, "expire", 3, 1000000, closeShort)
	e.txFail(t, "not stuck yet", "civil/public", "ExpireTender", td.id) // too early
	waitPast(td.opening + 30*day)
	e.tx(t, "civil/public", "ExpireTender", td.id)
	e.waitFlag(t, td.id, "TENDER_EXPIRED", "")
	e.waitTender(t, td.id, "FAILED")
}

func testWrongRoles(t *testing.T, e *env) {
	td := e.publish(t, "roles", 3, 1000000, closeShort)
	hexs := sha("x")
	e.txFail(t, "role", "bppa/bidder1", "PublishTender", uid("rolebid"), "t", "RFQ", hexs, hexs, "0", "1",
		strconv.FormatInt(time.Now().Unix()+3600, 10), strconv.FormatInt(time.Now().Unix()+3700, 10))
	e.txFail(t, "role", "lged/pe1", "RegisterBidder", "B777", hexs, hexs)
	e.txFail(t, "role", "lged/pe1", "RegisterProcuringEntity", "LGEDMSP")
	e.txFail(t, "role", "bppa/registrar1", "RecordBidSecurity", td.id, "B001", "BG", "10000", strconv.FormatInt(td.closing+121*day, 10))
	e.txFail(t, "role", "cag/toc-cag", "FinalizeEvaluation", td.id, strconv.FormatInt(td.est, 10), td.salt, "[]", "[]")
	e.txFail(t, "role", "lged/eng1", "RecordPayment", td.id, "1", "REF")
	e.txFail(t, "oversight body", "bppa/registrar1", "RegisterProcuringEntity", "CAGMSP") // oversight bodies are reserved
}

func testDeadlineEdges(t *testing.T, e *env) {
	td := e.publish(t, "edges", 3, 1000000, closeShort)
	e.placeBids(t, td, newBidr("bppa/bidder1", 950000, false, false))          // well before closing
	e.txFail(t, "closingAt not reached", "civil/public", "CloseTender", td.id) // before closing
	waitPast(td.closing)
	e.txFail(t, "closed", "bppa/bidder2", "SubmitBid", td.id, sha("late"), "ipfs://e2e/late")
}

// Amend writes TENDER (key policy PE AND BPPA AND CAG), so the PE, BPPA and CAG peers are all needed.
func testKeyLevelPolicy(t *testing.T, e *env) {
	td := e.publish(t, "keypol", 3, 1000000, 20*day)
	amend := func(orgs ...string) error {
		_, err := e.as(t, "lged/pe1").SubmitWithOrgs(orgs, "AmendTender", td.id, sha("d-"+strconv.Itoa(len(orgs))), strconv.FormatInt(td.closing+day, 10), sha("r"))
		return err
	}
	mustFail(t, amend("bppa", "bcc"), "ENDORSEMENT_POLICY_FAILURE", "amend without the PE")
	mustFail(t, amend("lged", "bppa"), "ENDORSEMENT_POLICY_FAILURE", "amend without CAG")
	if v := e.tender(t, td.id); v.Version != 1 {
		t.Fatalf("a rejected amendment changed the tender (version %d)", v.Version)
	}
	if err := amend("lged", "bppa", "cag"); err != nil {
		t.Fatalf("amend with PE, BPPA and CAG: %s", fabric.ErrorMessage(err))
	}
	e.sync(t, "lged/pe1")
	eventually(t, "version 2", func() error {
		if v := e.tender(t, td.id); v.Version != 2 {
			return errString("version " + strconv.Itoa(v.Version))
		}
		return nil
	})
}

type errString string

func (s errString) Error() string { return string(s) }

func testDefaultPolicy(t *testing.T, e *env) {
	td := e.publish(t, "defpol", 3, 1000000, closeShort)
	_, err := e.as(t, "bppa/bidder4").SubmitWithOrgs([]string{"bppa"}, "SubmitBid", td.id, sha("c"), "ipfs://e2e/c")
	mustFail(t, err, "ENDORSEMENT_POLICY_FAILURE", "SubmitBid endorsed by BPPA only (BCC missing)")
}

// Real encrypted packages in IPFS, key anchored on chain, 3-of-5 opening shares over the five TOC members.
func testThresholdOpening(t *testing.T, e *env) {
	holders := []string{"lged/toc1", "bppa/toc-bppa", "cag/toc-cag", "acc/toc-acc", "bcc/toc-bcc"}
	// the opening key is bound to the tender ID
	td := e.publishKey(t, "thr", 2, 1000000, closeBids, "")
	pub, shares, err := opening.Generate(td.id, holders, 3)
	if err != nil {
		t.Fatal(err)
	}
	keyHash, err := opening.KeyHash(pub)
	if err != nil {
		t.Fatal(err)
	}
	e.tx(t, "bppa/registrar1", "RegisterOpeningKey", td.id, keyHash)

	kubo := ipfs.Kubo{}
	bs := []*bidr{newBidr("bppa/bidder1", 950000, true, true), newBidr("bppa/bidder2", 1000000, true, true)}
	cids := map[string]string{}
	pkgs := map[string]sealed.Package{}
	for _, b := range bs {
		b.prepare(t, td)
		pkg, err := sealed.Encrypt(pub, sealed.Plain{TenderID: td.id, BidderID: b.id, Price: b.price, Salt: b.salt})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := pkg.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		cid, err := kubo.Add(raw)
		if err != nil {
			t.Fatalf("IPFS add: %v", err)
		}
		cids[b.id], pkgs[b.id] = cid, pkg
		e.tx(t, b.user, "SubmitBid", td.id, b.commit, cid)
		e.security(t, td, b.id)
	}
	e.closeTender(t, td)
	e.open(t, td)

	b := bs[0]
	var onChain bidView
	eventually(t, "bid readable", func() error {
		out, err := e.query(t, "civil/public", "GetBid", td.id, b.id) // OPENED: public now
		if err != nil {
			return err
		}
		return json.Unmarshal(out, &onChain)
	})
	k, err := hex.DecodeString(pkgs[b.id].K)
	if err != nil {
		t.Fatal(err)
	}
	partial := func(i int) opening.Partial {
		p, err := opening.PartialDecrypt(shares[i], k)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if _, err := opening.Combine(pub, k, []opening.Partial{partial(0), partial(1)}); err == nil {
		t.Fatal("two partials opened a 3-of-5 package")
	}
	s, err := opening.Combine(pub, k, []opening.Partial{partial(1), partial(3), partial(4)}) // BPPA, ACC, BCC
	if err != nil {
		t.Fatalf("three partials from three organisations: %v", err)
	}
	// the package comes back from IPFS by its on-chain CID, not from memory
	raw, err := kubo.Cat(onChain.PackageCID)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := sealed.ParsePackage(raw)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := sealed.DecryptWithS(pkg, s)
	if err != nil {
		t.Fatal(err)
	}
	if plain.Price != b.price || sealed.BidCommitment(td.id, b.id, plain.Price, plain.Salt) != onChain.Commitment {
		t.Fatalf("decrypted price %d does not open the on-chain commitment", plain.Price)
	}
	// the opening committee reveals the bid for the bidder
	if got := e.tx(t, "lged/toc1", "RevealBid", td.id, b.id, strconv.FormatInt(plain.Price, 10), plain.Salt); got != "REVEALED" {
		t.Fatalf("TOC reveal returned %q", got)
	}
	e.waitBid(t, td.id, b.id, "REVEALED")

	// a modified package cannot stand in for the one anchored on chain: its CID differs from the on-chain
	// packageCID (content addressing) and the key does not open it (AES-GCM authentication)
	tampered := append([]byte{}, raw...)
	tampered[len(tampered)/2] ^= 1
	if cid, err := kubo.Add(tampered); err != nil || cid == onChain.PackageCID {
		t.Fatalf("modified package has CID %q (err %v), want one different from the on-chain %s", cid, err, onChain.PackageCID)
	}
	if bad, err := sealed.ParsePackage(tampered); err == nil {
		if _, err := sealed.DecryptWithS(bad, s); err == nil {
			t.Fatal("a modified package decrypted")
		}
	}
}

// A bidder whose certificate no longer matches the registered fingerprint cannot bid; B005 is restored afterwards.
func testCertFingerprint(t *testing.T, e *env) {
	td := e.publish(t, "cert", 3, 1000000, closeShort)
	s := e.as(t, "bppa/bidder5")
	der := sha256.Sum256(s.Identity().Cert.Raw)
	real := hex.EncodeToString(der[:])
	e.tx(t, "bppa/registrar1", "UpdateBidderCert", "B005", sha("another cert"), sha("reason"))
	defer e.tx(t, "bppa/registrar1", "UpdateBidderCert", "B005", real, sha("restore"))
	e.txFail(t, "fingerprint", "bppa/bidder5", "SubmitBid", td.id, sha("c5"), "ipfs://e2e/c5")
}

// Five bidders on one tender submit at the same moment; with the BIDCOMMIT point read none may fail with
// PHANTOM_READ_CONFLICT (the SubmitBid range scan of the earlier version made them conflict). Plain Submit, no retry.
func testConcurrentBidders(t *testing.T, e *env) {
	td := e.publish(t, "conc", 3, 1000000, closeShort+30)
	var bs []*bidr
	for i := 1; i <= 5; i++ {
		b := newBidr("bppa/bidder"+strconv.Itoa(i), int64(900000+i*1000), false, false)
		b.prepare(t, td)
		e.as(t, b.user) // sessions are opened here, not in the goroutines
		bs = append(bs, b)
	}
	var wg sync.WaitGroup
	errs := make([]error, len(bs))
	for i, b := range bs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = e.as(t, b.user).Submit("SubmitBid", td.id, b.commit, "ipfs://e2e/"+td.id+"/"+b.id)
		}()
	}
	wg.Wait()
	e.sync(t, "bppa/bidder1")
	for i, err := range errs {
		if err != nil {
			t.Errorf("%s: concurrent SubmitBid failed: %s", bs[i].id, fabric.ErrorMessage(err))
		}
	}
	eventually(t, "five bids listed", func() error {
		out, err := e.query(t, "cag/auditor1", "ListBids", td.id)
		if err != nil {
			return err
		}
		var l []bidView
		if err := json.Unmarshal(out, &l); err != nil {
			return err
		}
		if len(l) != 5 {
			return errString(strconv.Itoa(len(l)) + " bids")
		}
		return nil
	})
}
