//go:build integration

package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

var (
	tenderIDRe  = regexp.MustCompile(`Tender ID: (T-\d{8}-[0-9A-F]{4})`)
	complaintRe = regexp.MustCompile(`Complaint reference: (C-[A-Za-z0-9]+-\d+)`)
)

// portalJourney walks one whole tender through the portal over HTTP, each step as its own account with its own
// cookie jar. Expected wall time 6-8 min: the idle waits are the closing (about 150 s after publishing), opening,
// standstill and IBAS payment; everything else is real Fabric transactions plus the portal's wait for all peers.
// T gets 24 rule days (120 s + the portal's 30 s) so the bid steps of every actor finish before it closes.
func portalJourney(t *testing.T, root string) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	defer func() { t.Logf("portal journey took %s", time.Since(start).Round(time.Second)) }()

	e := newEnv(t, root)
	// cur is the t of the running step: browsers and polls must fail that subtest, not the parent
	cur := t
	var all []*browser
	// poll runs f every 300 ms until it returns nil, the timeout passes or the journey's context ends.
	poll := func(what string, timeout time.Duration, f func() error) {
		cur.Helper()
		deadline := time.Now().Add(timeout)
		for {
			err := f()
			if err == nil {
				return
			}
			if ctx.Err() != nil || time.Now().After(deadline) {
				cur.Fatalf("%s: %v", what, err)
			}
			time.Sleep(300 * time.Millisecond)
		}
	}
	step := func(name string, f func(t *testing.T)) {
		cur.Helper()
		ok := t.Run(name, func(st *testing.T) {
			cur = st
			for _, b := range all {
				b.t = st
			}
			f(st)
		})
		cur = t
		for _, b := range all {
			b.t = t
		}
		if !ok || t.Failed() { // a failed step stops the journey
			t.FailNow()
		}
	}

	state := filepath.Join(t.TempDir(), "state")
	// not inside step(): the processes are killed when the test that started them ends, and they must outlive this step
	// IBAS pays only milestones approved from now on, not those of the earlier scenarios
	o := startOracles(t, root, state, e.height(t, "bppa/Admin"))
	base, creds := startPortal(t, root, state, o)
	testPortalLogin(t, base, creds)
	as := func(identity string) *browser {
		b := newBrowser(cur, base)
		all = append(all, b)
		b.login(identity, creds[identity])
		return b
	}
	pe, reg, b1, b2 := as("lged/pe1"), as("bppa/registrar1"), as("bppa/bidder1"), as("bppa/bidder2")
	bank, anon := as("bb/bank1"), newBrowser(t, base)
	all = append(all, anon)

	waitBody := func(b *browser, path, want string) string {
		cur.Helper()
		var body string
		poll(path+" shows "+want, 40*time.Second, func() error {
			code, got := b.do(path, nil)
			if code != 200 || !strings.Contains(got, want) {
				return fmt.Errorf("status %d, no %q", code, want)
			}
			body = got
			return nil
		})
		return body
	}
	type times struct {
		Status                                 string
		ClosingAt, OpeningAt, StandstillEndsAt int64
	}
	chain := func(id string) times {
		var v times
		if err := json.Unmarshal([]byte(anon.get("/api/tenders/"+id)), &v); err != nil {
			cur.Fatalf("/api/tenders/%s: %v", id, err)
		}
		return v
	}
	// waitPastUnix polls the clock (the chaincode judges by block time, so the grace is added)
	waitPastUnix := func(what string, unix int64) {
		cur.Helper()
		poll(what, 5*time.Minute, func() error {
			if time.Now().Unix() <= unix+grace {
				return errors.New("not yet")
			}
			return nil
		})
	}
	waitStatus := func(id, status string) {
		cur.Helper()
		poll("tender "+id+" status "+status, 40*time.Second, func() error {
			if s := chain(id).Status; s != status {
				return fmt.Errorf("status is %s", s)
			}
			return nil
		})
	}
	publish := func(title string, period int) string {
		_, body := pe.act("/act/publish", url.Values{"title": {title}, "method": {"RFQ"}, "estimate": {"1000000"},
			"bidSecurity": {"10000"}, "minBidders": {"3"}, "periodDays": {strconv.Itoa(period)}})
		m := tenderIDRe.FindStringSubmatch(body)
		if m == nil {
			cur.Fatalf("publish confirmation has no tender ID: %s", tail(body, 5))
		}
		reg.actTx("/act/register-key/"+m[1], nil)
		return m[1]
	}

	step("refusals: wrong role, missing token, foreign origin", func(t *testing.T) {
		csrf := csrfRe.FindStringSubmatch(b1.get("/inbox"))
		if csrf == nil {
			t.Fatal("inbox has no csrf token")
		}
		if code, _ := b1.do("/act/publish", url.Values{"csrf": {html.UnescapeString(csrf[1])}, "title": {"x"}}); code != 403 {
			t.Errorf("a bidder's POST to /act/publish: status %d, want 403", code)
		}
		if code, _ := pe.do("/act/close/T-20000101-0000", url.Values{}); code != 403 { // no csrf field
			t.Errorf("POST without csrf token: status %d, want 403", code)
		}
		peCSRF := csrfRe.FindStringSubmatch(pe.get("/inbox"))
		pe.origin = "http://evil.example"
		code, _ := pe.do("/act/close/T-20000101-0000", url.Values{"csrf": {html.UnescapeString(peCSRF[1])}})
		pe.origin = ""
		if code != 403 {
			t.Errorf("POST with a foreign Origin: status %d, want 403", code)
		}
	})

	var T string
	step("PE publishes T, registrar anchors the key", func(t *testing.T) { T = publish("Portal journey T", 24) })

	step("bidders bid, request guarantees; PE simulates competitors; bank approves", func(t *testing.T) {
		b1.actTx("/act/bid/"+T, url.Values{"price": {"900000"}})
		b1.act("/act/guarantee-request/"+T, nil)
		b2.actTx("/act/bid/"+T, url.Values{"price": {"950000"}})
		b2.act("/act/guarantee-request/"+T, nil)
		if txs, _ := pe.actTx("/act/simulate/"+T, nil); len(txs) != 3 {
			t.Errorf("simulate returned %d tx IDs, want 3", len(txs))
		}
		bank.act("/act/guarantee-approve/"+T+"/B001", nil)
		bank.act("/act/guarantee-approve/"+T+"/B002", nil)
	})

	step("a second tender W: bid, withdraw, amend (while T is open)", func(t *testing.T) {
		W := publish("Portal journey W", 40) // long: it must outlive publish, bid, withdraw and amend on a slow runner
		b2.actTx("/act/bid/"+W, url.Values{"price": {"980000"}})
		b2.actTx("/act/withdraw/"+W, nil)
		pe.actTx("/act/amend/"+W, url.Values{"extendDays": {"1"}, "reason": {"clarification of the site visit date"}})
		audit := waitBody(anon, "/tenders/"+W+"/audit", "TenderAmended")
		if !strings.Contains(audit, "BidWithdrawn") {
			t.Errorf("W audit page lacks BidWithdrawn")
		}
	})

	step("sealed bids stay private before opening", func(t *testing.T) {
		if page := b1.get("/tenders/" + T); !strings.Contains(page, "Withdraw your bid") || strings.Contains(page, "B002") {
			t.Errorf("bidder1's tender page must offer \"Withdraw your bid\" and not mention B002")
		}
		poll("public bid count", 40*time.Second, func() error {
			body := anon.get("/api/tenders/" + T + "/bids")
			var v struct{ Count int }
			if err := json.Unmarshal([]byte(body), &v); err != nil || v.Count != 5 || strings.Contains(body, "bidderID") {
				return fmt.Errorf("public bids answer: %s", body)
			}
			return nil
		})
	})

	step("closing: PE closes T, late simulate is refused", func(t *testing.T) {
		waitPastUnix("closing time of T", chain(T).ClosingAt)
		pe.actTx("/act/close/"+T, nil)
		pe.actFail("/act/simulate/"+T, nil, 400, "Bidding closed at")
	})

	step("opening: three approvals open T", func(t *testing.T) {
		waitPastUnix("opening time of T", chain(T).OpeningAt)
		for _, id := range []string{"lged/toc1", "bppa/toc-bppa", "cag/toc-cag"} {
			as(id).actTx("/act/approve-opening/"+T, nil)
		}
		waitStatus(T, "OPENED")
	})

	step("bidders reveal; third share reveals the simulated competitors", func(t *testing.T) {
		for _, b := range []*browser{b1, b2} {
			if _, body := b.actTx("/act/reveal/"+T, nil); !strings.Contains(body, "<li>Result: REVEALED</li>") {
				t.Errorf("%s reveal did not return REVEALED", b.identity)
			}
		}
		var last []string
		for _, id := range []string{"lged/toc1", "acc/toc-acc", "bcc/toc-bcc"} {
			last, _ = as(id).act("/act/share/"+T, nil) // the first two shares record no transaction
		}
		if len(last) != 3 { // only B003-B005: B001 and B002 reveal their own bids
			t.Errorf("third share returned %d tx IDs, want 3", len(last))
		}
		poll("five revealed bids", 40*time.Second, func() error {
			if n := strings.Count(pe.get("/tenders/"+T), "<td>REVEALED</td>"); n != 5 {
				return fmt.Errorf("%d revealed bids", n)
			}
			return nil
		})
	})

	step("evaluation and award approval", func(t *testing.T) {
		as("lged/tec1").actTx("/act/evaluate/"+T, url.Values{"milestones": {"900000"}})
		waitStatus(T, "EVALUATED")
		var w struct{ WinnerBidderID string }
		if err := json.Unmarshal([]byte(anon.get("/api/tenders/"+T)), &w); err != nil || w.WinnerBidderID != "B001" {
			t.Errorf("winner is %q, want B001 (%v)", w.WinnerBidderID, err)
		}
		// no wait after this: the standstill is only 35 s and the complaint must land inside it
		as("lged/hope1").actTx("/act/approve-award/"+T, nil)
	})

	step("complaint and its dismissal", func(t *testing.T) {
		_, body := b2.actTx("/act/complaint/"+T, url.Values{"grounds": {"The winning price looks abnormally low."}})
		m := complaintRe.FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("complaint confirmation has no reference: %s", tail(body, 5))
		}
		waitStatus(T, "UNDER_REVIEW")
		as("bppa/panel1").actTx("/act/resolve/"+T+"/"+m[1], url.Values{"decision": {"DISMISSED"}, "reasons": {"The price is within the estimate range."}})
		waitStatus(T, "AWARD_PROPOSED")
	})

	step("award and performance security", func(t *testing.T) {
		waitPastUnix("standstill end", chain(T).StandstillEndsAt)
		pe.actTx("/act/finalize-award/"+T, nil)
		waitStatus(T, "AWARDED")
		bank.act("/act/performance/"+T, url.Values{"amount": {"90000"}})
		waitStatus(T, "CONTRACTED")
	})

	step("milestone 1: engineer and monitor, IBAS pays", func(t *testing.T) {
		as("lged/eng1").actTx("/act/milestone/"+T+"/1", url.Values{"evidence": {"site visit report SV-1"}})
		as("civil/monitor1").actTx("/act/milestone/"+T+"/1", nil) // the second approver confirms the first one's evidence
		poll("milestone 1 PAID", 60*time.Second, func() error {
			out, err := e.query(t, "civil/public", "GetMilestone", T, "1")
			if err != nil {
				return err
			}
			var m struct{ Status string }
			if err := json.Unmarshal(out, &m); err != nil || m.Status != "PAID" {
				return fmt.Errorf("milestone is %s", out)
			}
			return nil
		})
	})

	step("registrar debars B005", func(t *testing.T) {
		reg.actTx("/act/debar", url.Values{"bidderID": {"B005"}, "untilDays": {"1"}, "orderRef": {"ORDER-" + T}})
	})

	step("final state as seen by an observer", func(t *testing.T) {
		mon := as("civil/monitor1")
		page := mon.get("/tenders/" + T)
		for _, want := range []string{"<dd>CONTRACTED</dd>", "B001 at 900000 BDT"} {
			if !strings.Contains(page, want) {
				t.Errorf("tender page lacks %q", want)
			}
		}
		audit := waitBody(anon, "/tenders/"+T+"/audit", "PaymentRecorded")
		if n := len(txidRe.FindAllString(audit, -1)); n < 20 {
			t.Errorf("audit page lists %d transaction IDs, want at least 20", n)
		}
		if sys := anon.get("/system"); !strings.Contains(sys, "7 of 7") {
			t.Errorf("system page does not show 7 of 7 orderers")
		}
	})
}
