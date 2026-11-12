package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"pcbd/internal/fabric"
)

// tenderState is GetTender as the portal reads it (JSON tags as the chaincode).
type tenderState struct {
	TenderID               string   `json:"tenderID"`
	Title                  string   `json:"title"`
	Method                 string   `json:"method"`
	Status                 string   `json:"status"`
	PEMSP                  string   `json:"peMSP"`
	MinBidders             int      `json:"minBidders"`
	WinnerBidderID         string   `json:"winnerBidderID"`
	PerformanceSecurityRef string   `json:"performanceSecurityRef"`
	ClosingAt              int64    `json:"closingAt"`
	OpeningAt              int64    `json:"openingAt"`
	StandstillEndsAt       int64    `json:"standstillEndsAt"`
	AwardedAt              int64    `json:"awardedAt"`
	WinningPrice           int64    `json:"winningPrice"`
	BidSecurityAmount      int64    `json:"bidSecurityAmount"`
	OpenComplaints         int      `json:"openComplaints"`
	OpeningMSPs            []string `json:"openingMSPs"`
	Milestones             []int64  `json:"milestones"`
}

type task struct {
	TenderID, Title, Action, Href string
	DueAt, AvailableAt            int64
	Optional                      bool
}

type bidView struct {
	BidderID         string `json:"bidderID"`
	Commitment       string `json:"commitment"`
	Status           string `json:"status"`
	Price            int64  `json:"price"`
	SecurityVerified bool   `json:"securityVerified"`
}

type guaranteeRequest struct {
	TenderID, BidderID              string
	Amount, ValidUntil, RequestedAt int64
}

type complaintView struct {
	ComplaintID string `json:"complaintID"`
	BidderID    string `json:"bidderID"`
	Status      string `json:"status"`
	FiledAt     int64  `json:"filedAt"`
}

type milestoneView struct {
	Status        string   `json:"status"`
	ApprovalRoles []string `json:"approvalRoles"`
}

// facts are the extra things a task rule needs, all read as the signed-in identity (a refusal leaves the zero value).
type facts struct {
	MyBid             *bidView
	KeyRegistered     bool
	SharesDealt       bool
	MyPartialsStored  bool
	CommittedBids     int
	GuaranteeRequests []guaranteeRequest
	Complaints        []complaintView
	Milestones        map[int]milestoneView
}

const (
	holdOpen         = "OPEN"
	complaintWindow  = 14 // rule days a panel has to decide
	performanceDays  = 28
	closeEarlySecond = 30 // the Close button appears this long before closing, as the chaincode also waits SkewGrace
)

func orgOf(identity string) string { o, _, _ := strings.Cut(identity, "/"); return o }

func ownMSP(identity string) string { return fabric.Orgs[orgOf(identity)].MSPID }

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// tasksFor is the rule table of the inbox: what the signed-in role can do next on tender t. With an empty tender it
// returns only the role-level tasks (publish, debar). It is pure: every read happened in factsFor.
func tasksFor(e rosterEntry, msp string, t tenderState, f facts, now int64, ts timescale) []task {
	var out []task
	add := func(action, href string, due, avail int64, optional bool) {
		out = append(out, task{TenderID: t.TenderID, Title: t.Title, Action: action, Href: href, DueAt: due, AvailableAt: avail, Optional: optional})
	}
	id := t.TenderID
	day := ts.Day
	switch e.Role {
	case rolePE:
		if id == "" {
			add("Publish a new tender", "/act/publish", 0, 0, false)
			break
		}
		switch t.Status {
		case "PUBLISHED":
			if now < t.ClosingAt {
				add("Amend tender (optional)", "/act/amend/"+id, t.ClosingAt, 0, true)
			}
			if now >= t.ClosingAt-closeEarlySecond {
				add("Close bidding", "/act/close/"+id, 0, t.ClosingAt+ts.Grace, false)
			}
			if e.Identity == "lged/pe1" && t.PEMSP == msp && now < t.ClosingAt && f.CommittedBids < t.MinBidders {
				add("Add simulated competing bids", "/act/simulate/"+id, t.ClosingAt, 0, true)
			}
		case "AWARD_PROPOSED":
			if t.OpenComplaints == 0 {
				add("Finalise award", "/act/finalize-award/"+id, 0, t.StandstillEndsAt+ts.Grace, false)
			}
		}
	case roleRegistrar:
		if id == "" {
			add("Debar a bidder", "/act/debar", 0, 0, false)
			break
		}
		if t.Status == "PUBLISHED" && f.SharesDealt && !f.KeyRegistered {
			add("Anchor the opening key", "/act/register-key/"+id, t.ClosingAt, 0, false)
		}
	case roleBidder:
		if id == "" {
			break
		}
		mine := f.MyBid
		switch t.Status {
		case "PUBLISHED":
			if f.KeyRegistered && now < t.ClosingAt && mine == nil {
				add("Submit a sealed bid", "/act/bid/"+id, t.ClosingAt, 0, false)
			}
			if mine != nil && mine.Status == "COMMITTED" {
				if !mine.SecurityVerified && len(f.GuaranteeRequests) == 0 {
					add("Ask your bank for the bid guarantee", "/act/guarantee-request/"+id, t.ClosingAt, 0, false)
				}
				if now < t.ClosingAt {
					add("Withdraw your bid (optional)", "/act/withdraw/"+id, t.ClosingAt, 0, true)
				}
			}
		case "OPENED":
			if mine != nil && mine.Status == "COMMITTED" && now < t.OpeningAt+ts.RevealWindow {
				add("Reveal your bid", "/act/reveal/"+id, t.OpeningAt+ts.RevealWindow, 0, false)
			}
		case "AWARD_PROPOSED", "UNDER_REVIEW":
			if mine != nil && t.WinnerBidderID != mine.BidderID && now < t.StandstillEndsAt {
				add("File a complaint (optional)", "/act/complaint/"+id, t.StandstillEndsAt, 0, true)
			}
		}
	case roleBank:
		if id == "" {
			break
		}
		if t.Status == "PUBLISHED" {
			for _, r := range f.GuaranteeRequests {
				add("Approve bid guarantee for "+r.BidderID, "/act/guarantee-approve/"+id+"/"+r.BidderID, t.ClosingAt, 0, false)
			}
		}
		if t.Status == "AWARDED" && t.PerformanceSecurityRef == "" {
			add("Issue the performance security", "/act/performance/"+id, t.AwardedAt+performanceDays*day, 0, false)
		}
	case roleTOC:
		if id == "" {
			break
		}
		if t.Status == "CLOSED" && !contains(t.OpeningMSPs, msp) {
			add("Approve opening", "/act/approve-opening/"+id, 0, t.OpeningAt+ts.Grace, false)
		}
		if t.Status == "OPENED" && f.CommittedBids > 0 && contains(tocHolders, e.Identity) && !f.MyPartialsStored {
			add("Provide your opening share", "/act/share/"+id, t.OpeningAt+ts.RevealWindow, 0, false)
		}
	case roleTEC:
		if t.Status == "OPENED" {
			avail := now
			if f.CommittedBids > 0 {
				avail = t.OpeningAt + ts.RevealWindow + ts.Grace
			}
			add("Finalise the evaluation", "/act/evaluate/"+id, 0, avail, false)
		}
	case roleHOPE:
		if t.Status == "EVALUATED" {
			add("Approve the award", "/act/approve-award/"+id, 0, 0, false)
		}
	case rolePanel:
		for _, c := range f.Complaints {
			if c.Status == holdOpen {
				add("Decide complaint "+c.ComplaintID, "/act/resolve/"+id+"/"+c.ComplaintID, c.FiledAt+complaintWindow*day, 0, false)
			}
		}
	case roleEngineer, roleMonitor:
		if t.Status != "CONTRACTED" {
			break
		}
		ns := make([]int, 0, len(f.Milestones))
		for n := range f.Milestones {
			ns = append(ns, n)
		}
		sort.Ints(ns)
		for _, n := range ns {
			m := f.Milestones[n]
			if m.Status != "PAID" && !contains(m.ApprovalRoles, e.Role) {
				add("Approve milestone "+itoa(n), "/act/milestone/"+id+"/"+itoa(n), 0, 0, false)
			}
		}
	case roleAuditor:
		if id != "" && t.Status != "CONTRACTED" && t.Status != "FAILED" {
			add("Review tender (oversight view)", "/tenders/"+id, 0, 0, true)
		}
	}
	return out
}

func itoa(n int) string { return strconv.Itoa(n) }

// readAs evaluates fn as the signed-in identity and decodes the JSON answer; a refusal or bad answer is "nothing to show".
func (p *portal) readAs(u *user, v any, fn string, args ...string) bool {
	b, err := p.gw.Evaluate(u.entry.Identity, fn, args...)
	if err != nil {
		if _, kind := classify(err); kind == errUnavailable { // a chaincode refusal is routine ("nothing to show"); an outage is not
			u.down.Store(true)
			log.Printf("read %s as %s: %s", fn, u.entry.Identity, fabric.ErrorMessage(err))
		}
		return false
	}
	return json.Unmarshal(b, v) == nil
}

func (p *portal) getTender(u *user, id string) (tenderState, bool) {
	var t tenderState
	ok := p.readAs(u, &t, "GetTender", id)
	if ok && t.TenderID == "" {
		t.TenderID = id
	}
	return t, ok
}

func (p *portal) readDirNames(rel ...string) []string {
	dir, err := p.st.path(rel...)
	if err != nil {
		return nil
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

func (p *portal) hasPartials(id, identity string) bool {
	for _, bidder := range p.readDirNames("partials", id) {
		if !validID(bidder) {
			continue
		}
		if p.st.exists("partials", id, bidder, username(identity)+".json") {
			return true
		}
	}
	return false
}

// factsFor gathers what the rules need for u on tender t; every chain read is made as u.
func (p *portal) factsFor(u *user, t tenderState) facts {
	var f facts
	id, ident := t.TenderID, u.entry.Identity
	switch u.entry.Role {
	case roleBidder:
		var bid bidView
		if bidder, err := p.gw.Attribute(ident, "bidderId"); err == nil && p.readAs(u, &bid, "GetBid", id, bidder) && bid.BidderID != "" {
			f.MyBid = &bid
			var r guaranteeRequest
			if p.st.readJSON("requests/"+id+"/"+bidder+".json", &r) == nil {
				f.GuaranteeRequests = []guaranteeRequest{r}
			}
		}
		if t.Status == "PUBLISHED" {
			f.KeyRegistered = p.readAs(u, &struct{}{}, "GetOpeningKey", id)
		}
	case rolePE:
		if t.Status == "PUBLISHED" {
			f.CommittedBids = p.committedBids(u, id)
		}
	case roleRegistrar:
		if t.Status == "PUBLISHED" {
			f.KeyRegistered = p.readAs(u, &struct{}{}, "GetOpeningKey", id)
			f.SharesDealt = p.st.exists("shares", id, "public.json")
		}
	case roleBank:
		for _, name := range p.readDirNames("requests", id) {
			var r guaranteeRequest
			if strings.HasSuffix(name, ".json") && p.st.readJSON("requests/"+id+"/"+name, &r) == nil {
				f.GuaranteeRequests = append(f.GuaranteeRequests, r)
			}
		}
	case roleTOC:
		if t.Status == "OPENED" {
			f.CommittedBids = p.committedBids(u, id)
			f.MyPartialsStored = p.hasPartials(id, ident)
		}
	case roleTEC:
		if t.Status == "OPENED" {
			f.CommittedBids = p.committedBids(u, id)
		}
	case rolePanel:
		if t.Status == "AWARD_PROPOSED" || t.Status == "UNDER_REVIEW" {
			p.readAs(u, &f.Complaints, "ListComplaints", id)
		}
	case roleEngineer, roleMonitor:
		if t.Status == "CONTRACTED" {
			f.Milestones = map[int]milestoneView{}
			for n := 1; n <= len(t.Milestones); n++ {
				m := milestoneView{Status: "PENDING"} // the chaincode creates the record at the first approval; before that it answers "not found"
				if p.readAs(u, &m, "GetMilestone", id, itoa(n)) || !u.down.Load() {
					f.Milestones[n] = m
				}
			}
		}
	}
	return f
}

func (p *portal) committedBids(u *user, id string) int {
	var bids []bidView
	p.readAs(u, &bids, "ListBids", id)
	n := 0
	for _, b := range bids {
		if b.Status == "COMMITTED" {
			n++
		}
	}
	return n
}

func (a *api) tenderIDs() []string {
	a.mu.Lock()
	ids := make([]string, 0, len(a.idx))
	for id := range a.idx {
		ids = append(ids, id)
	}
	a.mu.Unlock()
	sort.Sort(sort.Reverse(sort.StringSlice(ids))) // IDs start with the date, so this is newest first
	return ids
}

func (a *api) audit(id string) []auditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	if e, ok := a.idx[id]; ok {
		return append([]auditEvent(nil), e.audit...)
	}
	return nil
}

const (
	inboxLimit           = 20
	inboxReaders         = 4
	inboxDeadlineDefault = 8 * time.Second
)

var inboxDeadline = inboxDeadlineDefault // a var so tests can shorten it

type inboxData struct {
	Waiting, Optional, Upcoming []task
}

func (p *portal) inboxPage(w http.ResponseWriter, r *http.Request, u *user) {
	now := p.now().Unix()
	seen := map[string]bool{}
	var all []task
	collect := func(ts []task) {
		for _, t := range ts {
			if !seen[t.Href] {
				seen[t.Href] = true
				all = append(all, t)
			}
		}
	}
	collect(tasksFor(u.entry, ownMSP(u.entry.Identity), tenderState{}, facts{}, now, p.ts))
	ids := p.api.tenderIDs()
	if len(ids) > inboxLimit {
		ids = ids[:inboxLimit]
	}
	// Read the tenders concurrently (a few at a time) and give the whole page a deadline, so one unhealthy peer cannot stall it.
	results := make([][]task, len(ids))
	sem := make(chan struct{}, inboxReaders)
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if u.down.Load() { // the ledger is down: stop piling up reads
				return
			}
			if t, ok := p.getTender(u, id); ok {
				results[i] = tasksFor(u.entry, ownMSP(u.entry.Identity), t, p.factsFor(u, t), now, p.ts)
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(inboxDeadline):
		u.down.Store(true)
	}
	if u.down.Load() {
		p.fail(w, r, u, http.StatusServiceUnavailable, "Service temporarily unavailable", unavailableMsg)
		return
	}
	for _, ts := range results {
		collect(ts)
	}
	var d inboxData
	for _, t := range all {
		switch {
		case t.AvailableAt > now:
			d.Upcoming = append(d.Upcoming, t)
		case t.Optional:
			d.Optional = append(d.Optional, t)
		default:
			d.Waiting = append(d.Waiting, t)
		}
	}
	p.render(w, r, http.StatusOK, "inbox", page{Title: "Your tasks", User: u, Data: d})
}

type bidRow struct {
	BidderID, Status, Commitment string
	Price                        int64
	HasPrice                     bool
}

type flagRow struct {
	Code, Subject, Detail string
	RaisedAt              int64
}

type tenderPageData struct {
	T          tenderState
	Bids       []bidRow
	Flags      []flagRow
	Complaints []complaintView
	MyPrice    int64
	HasMyPrice bool
	Tasks      []task
}

func (p *portal) tenderPage(w http.ResponseWriter, r *http.Request, u *user) {
	id := r.PathValue("id")
	if !validID(id) {
		p.fail(w, r, u, http.StatusBadRequest, "Bad request", "That tender reference is not valid.")
		return
	}
	t, ok := p.getTender(u, id)
	if !ok && u.down.Load() {
		p.fail(w, r, u, http.StatusServiceUnavailable, "Service temporarily unavailable", unavailableMsg)
		return
	}
	if !ok {
		p.fail(w, r, u, http.StatusNotFound, "Tender not found", "There is no tender "+id+" that your account can see.")
		return
	}
	d := tenderPageData{T: t}
	var bids []struct {
		BidderID, Status, Commitment string
		Price                        int64
	}
	p.readAs(u, &bids, "ListBids", id)
	for _, b := range bids {
		d.Bids = append(d.Bids, bidRow{b.BidderID, b.Status, b.Commitment, b.Price, b.Price != 0})
	}
	p.readAs(u, &d.Flags, "ListFlags", id)
	p.readAs(u, &d.Complaints, "ListComplaints", id)
	if u.entry.Role == roleBidder {
		if bidder, err := p.gw.Attribute(u.entry.Identity, "bidderId"); err == nil {
			if sec, err := p.loadSecret(u.entry.Identity, id, bidder); err == nil {
				d.MyPrice, d.HasMyPrice = sec.Price, true
			}
		}
	}
	d.Tasks = tasksFor(u.entry, ownMSP(u.entry.Identity), t, p.factsFor(u, t), p.now().Unix(), p.ts)
	if u.down.Load() {
		p.fail(w, r, u, http.StatusServiceUnavailable, "Service temporarily unavailable", unavailableMsg)
		return
	}
	p.render(w, r, http.StatusOK, "tender", page{Title: t.Title + " (" + id + ")", User: u, Data: d})
}

type auditData struct {
	TenderID string
	Events   []auditEvent
}

// auditPage is public: event names, transaction IDs and block numbers carry no bid content.
func (p *portal) auditPage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validID(id) {
		p.fail(w, r, nil, http.StatusBadRequest, "Bad request", "That tender reference is not valid.")
		return
	}
	p.api.mu.Lock()
	_, known := p.api.idx[id]
	p.api.mu.Unlock()
	if !known {
		p.fail(w, r, nil, http.StatusNotFound, "Tender not found", "There is no tender "+id+".")
		return
	}
	p.render(w, r, http.StatusOK, "audit", page{Title: "Audit trail of " + id, User: p.optUser(r), Data: auditData{id, p.api.audit(id)}})
}
