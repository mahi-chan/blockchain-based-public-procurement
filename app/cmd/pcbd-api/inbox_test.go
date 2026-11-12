package main

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

var showcase = timescales["showcase"]

func entryOf(id string) rosterEntry { e, _ := rosterByIdentity(id); return e }

func has(ts []task, action string) bool {
	for _, t := range ts {
		if t.Action == action {
			return true
		}
	}
	return false
}

func TestTasksFor(t *testing.T) {
	const now = 1000
	pub := tenderState{TenderID: "T1", Title: "Road", Status: "PUBLISHED", ClosingAt: 2000, OpeningAt: 2020, PEMSP: "LGEDMSP"}
	opened := tenderState{TenderID: "T1", Status: "OPENED", OpeningAt: 900}
	proposed := tenderState{TenderID: "T1", Status: "AWARD_PROPOSED", WinnerBidderID: "B002", StandstillEndsAt: 3000}
	committed := &bidView{BidderID: "B001", Status: "COMMITTED"}
	cases := []struct {
		name  string
		who   string
		t     tenderState
		f     facts
		now   int64
		want  string
		wants bool
	}{
		{"pe publish", "lged/pe1", tenderState{}, facts{}, now, "Publish a new tender", true},
		{"pe publish only role-level without tender", "lged/pe1", tenderState{}, facts{}, now, "Amend tender (optional)", false},
		{"pe amend before closing", "lged/pe1", pub, facts{}, now, "Amend tender (optional)", true},
		{"pe amend after closing", "lged/pe1", pub, facts{}, 2001, "Amend tender (optional)", false},
		{"pe close near closing", "lged/pe1", pub, facts{}, 1980, "Close bidding", true},
		{"pe close too early", "lged/pe1", pub, facts{}, 1969, "Close bidding", false},
		{"pe finalise award", "lged/pe1", proposed, facts{}, now, "Finalise award", true},
		{"pe finalise award blocked by complaint", "lged/pe1", tenderState{TenderID: "T1", Status: "AWARD_PROPOSED", OpenComplaints: 1}, facts{}, now, "Finalise award", false},
		{"registrar anchor", "bppa/registrar1", pub, facts{SharesDealt: true}, now, "Anchor the opening key", true},
		{"registrar anchor twice", "bppa/registrar1", pub, facts{SharesDealt: true, KeyRegistered: true}, now, "Anchor the opening key", false},
		{"registrar anchor without shares", "bppa/registrar1", pub, facts{}, now, "Anchor the opening key", false},
		{"registrar debar", "bppa/registrar1", tenderState{}, facts{}, now, "Debar a bidder", true},
		{"bidder submits", "bppa/bidder1", pub, facts{KeyRegistered: true}, now, "Submit a sealed bid", true},
		{"bidder with a bid does not submit again", "bppa/bidder1", pub, facts{KeyRegistered: true, MyBid: committed}, now, "Submit a sealed bid", false},
		{"bidder waits for the registered key", "bppa/bidder1", pub, facts{}, now, "Submit a sealed bid", false},
		{"bidder asks bank", "bppa/bidder1", pub, facts{MyBid: committed}, now, "Ask your bank for the bid guarantee", true},
		{"bidder already asked", "bppa/bidder1", pub, facts{MyBid: committed, GuaranteeRequests: []guaranteeRequest{{}}}, now, "Ask your bank for the bid guarantee", false},
		{"bidder secured", "bppa/bidder1", pub, facts{MyBid: &bidView{BidderID: "B001", Status: "COMMITTED", SecurityVerified: true}}, now, "Ask your bank for the bid guarantee", false},
		{"bidder withdraws", "bppa/bidder1", pub, facts{MyBid: committed}, now, "Withdraw your bid (optional)", true},
		{"bidder cannot withdraw after closing", "bppa/bidder1", pub, facts{MyBid: committed}, 2000, "Withdraw your bid (optional)", false},
		{"bidder reveals", "bppa/bidder1", opened, facts{MyBid: committed}, now, "Reveal your bid", true},
		{"bidder reveal window over", "bppa/bidder1", opened, facts{MyBid: committed}, 900 + 600, "Reveal your bid", false},
		{"bidder already revealed", "bppa/bidder1", opened, facts{MyBid: &bidView{Status: "REVEALED"}}, now, "Reveal your bid", false},
		{"loser complains", "bppa/bidder1", proposed, facts{MyBid: committed}, now, "File a complaint (optional)", true},
		{"winner does not complain", "bppa/bidder2", proposed, facts{MyBid: &bidView{BidderID: "B002"}}, now, "File a complaint (optional)", false},
		{"complaint window over", "bppa/bidder1", proposed, facts{MyBid: committed}, 3000, "File a complaint (optional)", false},
		{"no bid no complaint", "bppa/bidder1", proposed, facts{}, now, "File a complaint (optional)", false},
		{"bank approves request", "bb/bank1", pub, facts{GuaranteeRequests: []guaranteeRequest{{BidderID: "B001"}}}, now, "Approve bid guarantee for B001", true},
		{"bank nothing pending", "bb/bank1", pub, facts{}, now, "Approve bid guarantee for B001", false},
		{"bank performance security", "bb/bank1", tenderState{TenderID: "T1", Status: "AWARDED"}, facts{}, now, "Issue the performance security", true},
		{"bank performance already issued", "bb/bank1", tenderState{TenderID: "T1", Status: "AWARDED", PerformanceSecurityRef: "P1"}, facts{}, now, "Issue the performance security", false},
		{"toc approves opening", "bppa/toc-bppa", tenderState{TenderID: "T1", Status: "CLOSED"}, facts{}, now, "Approve opening", true},
		{"toc already approved", "bppa/toc-bppa", tenderState{TenderID: "T1", Status: "CLOSED", OpeningMSPs: []string{"BPPAMSP"}}, facts{}, now, "Approve opening", false},
		{"toc shares", "bppa/toc-bppa", opened, facts{CommittedBids: 2}, now, "Provide your opening share", true},
		{"toc shared already", "bppa/toc-bppa", opened, facts{CommittedBids: 2, MyPartialsStored: true}, now, "Provide your opening share", false},
		{"toc nothing to open", "bppa/toc-bppa", opened, facts{}, now, "Provide your opening share", false},
		{"tec evaluates", "lged/tec1", opened, facts{CommittedBids: 1}, now, "Finalise the evaluation", true},
		{"tec not before opened", "lged/tec1", pub, facts{}, now, "Finalise the evaluation", false},
		{"hope approves", "lged/hope1", tenderState{TenderID: "T1", Status: "EVALUATED"}, facts{}, now, "Approve the award", true},
		{"hope not before evaluated", "lged/hope1", opened, facts{}, now, "Approve the award", false},
		{"panel decides", "bppa/panel1", proposed, facts{Complaints: []complaintView{{ComplaintID: "C1", Status: "OPEN"}}}, now, "Decide complaint C1", true},
		{"panel resolved", "bppa/panel1", proposed, facts{Complaints: []complaintView{{ComplaintID: "C1", Status: "UPHELD"}}}, now, "Decide complaint C1", false},
		{"engineer milestone", "lged/eng1", tenderState{TenderID: "T1", Status: "CONTRACTED"}, facts{Milestones: map[int]milestoneView{1: {Status: "PENDING"}}}, now, "Approve milestone 1", true},
		{"engineer already approved", "lged/eng1", tenderState{TenderID: "T1", Status: "CONTRACTED"}, facts{Milestones: map[int]milestoneView{1: {Status: "PENDING", ApprovalRoles: []string{"ENGINEER"}}}}, now, "Approve milestone 1", false},
		{"monitor still needed", "civil/monitor1", tenderState{TenderID: "T1", Status: "CONTRACTED"}, facts{Milestones: map[int]milestoneView{1: {Status: "PENDING", ApprovalRoles: []string{"ENGINEER"}}}}, now, "Approve milestone 1", true},
		{"paid milestone", "civil/monitor1", tenderState{TenderID: "T1", Status: "CONTRACTED"}, facts{Milestones: map[int]milestoneView{1: {Status: "PAID"}}}, now, "Approve milestone 1", false},
		{"auditor oversight", "cag/auditor1", pub, facts{}, now, "Review tender (oversight view)", true},
		{"auditor skips finished", "cag/auditor1", tenderState{TenderID: "T1", Status: "CONTRACTED"}, facts{}, now, "Review tender (oversight view)", false},
	}
	for _, c := range cases {
		got := tasksFor(entryOf(c.who), ownMSP(c.who), c.t, c.f, c.now, showcase)
		if has(got, c.want) != c.wants {
			t.Errorf("%s: %q present=%v, want %v (%+v)", c.name, c.want, !c.wants, c.wants, got)
		}
	}
}

func TestTasksForSimulateBids(t *testing.T) {
	const act = "Add simulated competing bids"
	pub := tenderState{TenderID: "T1", Status: "PUBLISHED", ClosingAt: 2000, PEMSP: "LGEDMSP", MinBidders: 3}
	other := pub
	other.PEMSP = "BPPAMSP"
	closed := pub
	closed.Status = "CLOSED"
	for _, c := range []struct {
		name string
		who  string
		t    tenderState
		f    facts
		now  int64
		want bool
	}{
		{"pe1 below minimum", "lged/pe1", pub, facts{CommittedBids: 2}, 1000, true},
		{"minimum met", "lged/pe1", pub, facts{CommittedBids: 3}, 1000, false},
		{"after closing time", "lged/pe1", pub, facts{}, 2000, false},
		{"closed tender", "lged/pe1", closed, facts{}, 1000, false},
		{"another entity's tender", "lged/pe1", other, facts{}, 1000, false},
		{"bidder", "bppa/bidder1", pub, facts{}, 1000, false},
		{"tec", "lged/tec1", pub, facts{}, 1000, false},
	} {
		if got := has(tasksFor(entryOf(c.who), ownMSP(c.who), c.t, c.f, c.now, showcase), act); got != c.want {
			t.Errorf("%s: present=%v, want %v", c.name, got, c.want)
		}
	}
	for _, tk := range tasksFor(entryOf("lged/pe1"), "LGEDMSP", pub, facts{}, 1000, showcase) {
		if tk.Action == act && tk.Href != "/act/simulate/T1" {
			t.Fatal(tk)
		}
	}
}

func TestTasksForTimesAndHrefs(t *testing.T) {
	pub := tenderState{TenderID: "T1", Status: "PUBLISHED", ClosingAt: 2000}
	got := tasksFor(entryOf("lged/pe1"), "LGEDMSP", pub, facts{}, 1990, showcase)
	for _, tk := range got {
		if tk.Action == "Close bidding" && (tk.Href != "/act/close/T1" || tk.AvailableAt != 2005) {
			t.Fatal(tk)
		}
	}
	ev := tasksFor(entryOf("lged/tec1"), "LGEDMSP", tenderState{TenderID: "T1", Status: "OPENED", OpeningAt: 100}, facts{CommittedBids: 2}, 5, showcase)
	if len(ev) != 1 || ev[0].AvailableAt != 100+600+5 {
		t.Fatal(ev)
	}
	if ev := tasksFor(entryOf("lged/tec1"), "LGEDMSP", tenderState{TenderID: "T1", Status: "OPENED"}, facts{}, 5, showcase); ev[0].AvailableAt != 5 {
		t.Fatal(ev)
	}
}

const tenderJSON = `{"tenderID":"T1","title":"Road","method":"RFQ","status":"PUBLISHED","peMSP":"LGEDMSP","closingAt":1800000200,"openingAt":1800000220}`

func inboxPortal(t *testing.T) (*portal, *fakeGW) {
	p, gw, _ := newTestPortal(t)
	p.ts = showcase
	p.api.track("TenderPublished", []byte(`{"tenderID":"T1"}`), strings.Repeat("ab", 32), 9)
	return p, gw
}

func TestInboxPageListsTasksWithCountdowns(t *testing.T) {
	p, gw := inboxPortal(t)
	gw.data["lged/pe1|GetTender|T1"] = tenderJSON
	rec := getAs(t, p.handler(), "/inbox", p.login(t, "lged/pe1"))
	b := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(b, "Amend tender (optional)") || !strings.Contains(b, "data-countdown") || !strings.Contains(b, "Publish a new tender") || !strings.Contains(b, "Optional") {
		t.Fatal(rec.Code, b)
	}
	checkPage(t, b)
}

func TestInboxReadsAsLoggedInUser(t *testing.T) {
	p, gw := inboxPortal(t)
	gw.data["bppa/bidder1|GetTender|T1"] = tenderJSON
	called := []string{}
	spy := &spyGW{fakeGW: gw, log: &called}
	p.gw = spy
	getAs(t, p.handler(), "/inbox", p.login(t, "bppa/bidder1"))
	joined := strings.Join(called, "\n")
	if !strings.Contains(joined, "bppa/bidder1|GetTender|T1") || strings.Contains(joined, "civil/public") {
		t.Fatal(joined)
	}
}

type spyGW struct {
	*fakeGW
	log *[]string
}

func (s *spyGW) Evaluate(identity, fn string, args ...string) ([]byte, error) {
	*s.log = append(*s.log, gwKey(identity, fn, args))
	return s.fakeGW.Evaluate(identity, fn, args...)
}

func TestReadRefusalMeansNothingToShow(t *testing.T) {
	p, gw := inboxPortal(t)
	gw.data["bppa/bidder1|GetTender|T1"] = tenderJSON
	gw.errs["bppa/bidder1|GetBid|T1|B001"] = ccErr("confidential")
	rec := getAs(t, p.handler(), "/inbox", p.login(t, "bppa/bidder1"))
	b := rec.Body.String()
	if rec.Code != 200 || strings.Contains(b, "Ask your bank") || strings.Contains(b, "error-summary") || strings.Contains(b, "10.1.1.1") {
		t.Fatal(rec.Code, b)
	}
}

func TestTenderPageShowsOnlyWhatChaincodeReturns(t *testing.T) {
	p, gw := inboxPortal(t)
	gw.data["bppa/bidder1|GetTender|T1"] = tenderJSON
	gw.data["bppa/bidder1|ListBids|T1"] = `[{"bidderID":"","commitment":"c1","status":"COMMITTED"}]`
	gw.data["bppa/bidder1|ListFlags|T1"] = `[{"code":"X","subject":"s","detail":"d"}]`
	rec := getAs(t, p.handler(), "/tenders/T1", p.login(t, "bppa/bidder1"))
	b := rec.Body.String()
	if rec.Code != 200 || strings.Contains(b, "B002") || !strings.Contains(b, "c1") || !strings.Contains(b, "/tenders/T1/audit") {
		t.Fatal(rec.Code, b)
	}
	checkPage(t, b)
	// a stored secret shows the bidder its own sealed price
	dir, _ := p.secretDir("bppa-bidder1")
	if err := saveTestSecret(dir, "T1", "B001", 900000); err != nil {
		t.Fatal(err)
	}
	if b := getAs(t, p.handler(), "/tenders/T1", p.login(t, "bppa/bidder1")).Body.String(); !strings.Contains(b, "900000") {
		t.Fatal("own price missing")
	}
	// an unreachable ledger is a 503 notice without detail
	gw.errs["bppa/bidder2|GetTender|T1"] = errors.New("rpc error: dial 10.1.1.1")
	rec = getAs(t, p.handler(), "/tenders/T1", p.login(t, "bppa/bidder2"))
	if rec.Code != 503 || strings.Contains(rec.Body.String(), "10.1.1.1") { // an outage, not "not found"
		t.Fatal(rec.Code)
	}
}

func TestAuditPagePublicListsTxIDs(t *testing.T) {
	p, _ := inboxPortal(t)
	rec := getAs(t, p.handler(), "/tenders/T1/audit", nil)
	b := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(b, strings.Repeat("ab", 32)) || !strings.Contains(b, "TenderPublished") {
		t.Fatal(rec.Code, b)
	}
	checkPage(t, b)
	if rec := getAs(t, p.handler(), "/tenders/T9/audit", nil); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
}

func TestTrackDedupesReplayedEvents(t *testing.T) {
	a := &api{idx: map[string]*entry{}}
	tx := strings.Repeat("cd", 32)
	for range 3 {
		a.track("TenderPublished", []byte(`{"tenderID":"T1"}`), tx, 4)
	}
	a.track("BidCommitted", []byte(`{"tenderID":"T1"}`), tx, 4) // same tx, other event: kept
	if got := a.audit("T1"); len(got) != 2 || got[0].Block != 4 {
		t.Fatal(got)
	}
	for i := range maxAudit + 10 {
		a.track("BidCommitted", []byte(`{"tenderID":"T1"}`), strings.Repeat("0", 60)+string(rune('a'+i%26))+string(rune('a'+i/26%26))+string(rune('a'+i/676))+"x", 5)
	}
	if len(a.audit("T1")) != maxAudit {
		t.Fatal("audit list not capped")
	}
	if a.audit("none") != nil {
		t.Fatal()
	}
	a.track("TenderPublished", []byte(`{"tenderID":"T2"}`), "x", 1)
	if ids := a.tenderIDs(); len(ids) != 2 || ids[0] != "T2" {
		t.Fatal(ids)
	}
}

func TestTenderIDInURLValidated(t *testing.T) {
	p, _ := inboxPortal(t)
	c := p.login(t, "lged/pe1")
	for _, bad := range []string{"/tenders/..%2Fx", "/tenders/a%00b", "/tenders/" + strings.Repeat("a", 200), "/tenders/..%2F..%2Fetc/audit", "/tenders/a%20b"} {
		for _, cookie := range []*http.Cookie{c, nil} {
			rec := getAs(t, p.handler(), bad, cookie)
			if rec.Code != 400 && rec.Code != 404 && !(cookie == nil && rec.Code == 303) {
				t.Errorf("%s: %d", bad, rec.Code)
			}
		}
	}
	if rec := getAs(t, p.handler(), "/tenders/..%2Fx", c); rec.Code != 400 {
		t.Fatal(rec.Code)
	}
}
