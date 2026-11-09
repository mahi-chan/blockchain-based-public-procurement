package main

import (
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	testRun   func(in form) (confirmation, []fieldError, error)
	testCalls int
)

func init() {
	registerAction(&action{Name: "test", Title: "Test step", Intro: "Intro text", Roles: []string{rolePE}, Custodial: true,
		Fields: func(p *portal, u *user, id, sub string) ([]field, form) {
			return []field{{Name: "price", Label: "Price", Kind: "number", Required: true, Hint: "Whole BDT"}, {Name: "note", Label: "Note", Kind: "textarea", Max: 10},
				{Name: "kind", Label: "Kind", Kind: "select", Options: []string{"A", "B"}}}, form{"kind": "B"}
		},
		Run: func(p *portal, u *user, id, sub string, in form) (confirmation, []fieldError, error) {
			testCalls++
			return testRun(in)
		}})
}

func actPortal(t *testing.T) (*portal, string) {
	p, _, _ := newTestPortal(t)
	testCalls = 0
	testRun = func(in form) (confirmation, []fieldError, error) {
		return confirmation{Action: "Done it", TenderID: "T1", Txs: []txRef{{"Test", strings.Repeat("0", 63) + "7", 7}}}, nil, nil
	}
	return p, "lged/pe1"
}

func doAct(t *testing.T, p *portal, who, path string, v url.Values, csrf bool) (code int, body, loc string, cookieJar func() string) {
	c := p.login(t, who)
	tok := ""
	if csrf {
		tok = csrfOf(t, getAs(t, p.handler(), "/inbox", c).Body.String())
	}
	rec := postForm(t, p.handler(), path, c, tok, v)
	return rec.Code, rec.Body.String(), rec.Header().Get("Location"), nil
}

func TestActionPostWithoutCSRFIs403(t *testing.T) {
	p, who := actPortal(t)
	code, _, _, _ := doAct(t, p, who, "/act/test/T1", url.Values{"price": {"5"}}, false)
	if code != 403 || testCalls != 0 {
		t.Fatal(code, testCalls)
	}
}

func TestActionGetShowsFormWithCustodialNotice(t *testing.T) {
	p, who := actPortal(t)
	b := getAs(t, p.handler(), "/act/test/T1", p.login(t, who)).Body.String()
	for _, want := range []string{"Intro text", "custodial gateway", `id="f-price"`, `id="h-price"`, `<option value="B" selected>`} {
		if !strings.Contains(b, want) {
			t.Errorf("missing %q", want)
		}
	}
	checkPage(t, b)
}

func TestActionFieldErrorsRenderSummary(t *testing.T) {
	p, who := actPortal(t)
	code, b, _, _ := doAct(t, p, who, "/act/test/T1", url.Values{"price": {""}, "note": {"01234567890"}, "kind": {"Z"}}, true)
	if code != 400 || testCalls != 0 || !strings.Contains(b, `href="#f-price"`) || !strings.Contains(b, `href="#f-note"`) || !strings.Contains(b, `href="#f-kind"`) {
		t.Fatal(code, b)
	}
	checkPage(t, b)
	testRun = func(in form) (confirmation, []fieldError, error) {
		return confirmation{}, []fieldError{{"price", "Enter a whole number"}}, nil
	}
	code, b, _, _ = doAct(t, p, who, "/act/test/T1", url.Values{"price": {"1,000"}}, true)
	if code != 400 || !strings.Contains(b, "Enter a whole number") || !strings.Contains(b, `value="1,000"`) {
		t.Fatal(code, b)
	}
}

func TestChaincodeRefusalShownVerbatim(t *testing.T) {
	p, who := actPortal(t)
	msg := "bids of tender T1 are confidential until it is opened"
	testRun = func(in form) (confirmation, []fieldError, error) {
		return confirmation{}, nil, ccErr(msg)
	}
	code, b, _, _ := doAct(t, p, who, "/act/test/T1", url.Values{"price": {"5"}}, true)
	if code != 422 || !strings.Contains(b, msg) {
		t.Fatal(code, b)
	}
	checkPage(t, b)
}

func TestGatewayDownIs503WithoutDetail(t *testing.T) {
	p, who := actPortal(t)
	testRun = func(in form) (confirmation, []fieldError, error) {
		return confirmation{}, nil, status.Error(codes.Unavailable, "dial tcp 127.0.0.1:7051: connect: refused")
	}
	code, b, _, _ := doAct(t, p, who, "/act/test/T1", url.Values{"price": {"5"}}, true)
	if code != 503 || strings.Contains(b, "7051") || !strings.Contains(b, "Nothing was recorded") {
		t.Fatal(code, b)
	}
}

func TestStatusErrorPicksCode(t *testing.T) {
	p, who := actPortal(t)
	testRun = func(in form) (confirmation, []fieldError, error) {
		return confirmation{}, nil, &statusError{409, "You already submitted a bid for T1"}
	}
	code, b, _, _ := doAct(t, p, who, "/act/test/T1", url.Values{"price": {"5"}}, true)
	if code != 409 || !strings.Contains(b, "You already submitted a bid for T1") {
		t.Fatal(code, b)
	}
}

func TestSuccessRedirectsToDoneWithTxID(t *testing.T) {
	p, who := actPortal(t)
	c := p.login(t, who)
	tok := csrfOf(t, getAs(t, p.handler(), "/inbox", c).Body.String())
	rec := postForm(t, p.handler(), "/act/test/T1", c, tok, url.Values{"price": {"5"}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/done" {
		t.Fatal(rec.Code, rec.Body)
	}
	b := getAs(t, p.handler(), "/done", c).Body.String()
	for _, want := range []string{`id="txid"`, strings.Repeat("0", 63) + "7", `id="signer"`, "lged/pe1", `class="mono txid"`, "/tenders/T1/audit"} {
		if !strings.Contains(b, want) {
			t.Errorf("done lacks %q", want)
		}
	}
	checkPage(t, b)
	if b := getAs(t, p.handler(), "/done", c).Body.String(); strings.Contains(b, `id="txid"`) || !strings.Contains(b, "nothing to confirm") {
		t.Fatal("flash shown twice", b)
	}
}

func TestDonePageWithoutTransaction(t *testing.T) {
	p, who := actPortal(t)
	testRun = func(in form) (confirmation, []fieldError, error) {
		return confirmation{Action: "Request sent", Notes: []string{"The bank officer approves it."}}, nil, nil
	}
	c := p.login(t, who)
	tok := csrfOf(t, getAs(t, p.handler(), "/inbox", c).Body.String())
	postForm(t, p.handler(), "/act/test/T1", c, tok, url.Values{"price": {"5"}})
	b := getAs(t, p.handler(), "/done", c).Body.String()
	if !strings.Contains(b, "Request sent") || !strings.Contains(b, "The bank officer approves it.") || strings.Contains(b, `id="txid"`) {
		t.Fatal(b)
	}
	checkPage(t, b)
}

func TestWrongRoleIs403(t *testing.T) {
	p, _ := actPortal(t)
	rec := getAs(t, p.handler(), "/act/test/T1", p.login(t, "bppa/bidder1"))
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "procuring entity officer") {
		t.Fatal(rec.Code, rec.Body)
	}
	code, _, _, _ := doAct(t, p, "bppa/bidder1", "/act/test/T1", url.Values{"price": {"5"}}, true)
	if code != 403 || testCalls != 0 {
		t.Fatal(code, testCalls)
	}
	if rec := getAs(t, p.handler(), "/act/nosuch", p.login(t, "lged/pe1")); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
}

func TestBadIDInPathIs400BeforeRun(t *testing.T) {
	p, who := actPortal(t)
	c := p.login(t, who)
	tok := csrfOf(t, getAs(t, p.handler(), "/inbox", c).Body.String())
	for _, bad := range []string{"/act/test/..%2F..%2Fx", "/act/test/T1/..%2Fx", "/act/test/a%00b", "/act/test/" + strings.Repeat("a", 200), "/act/test/a%20b"} {
		if rec := postForm(t, p.handler(), bad, c, tok, url.Values{"price": {"5"}}); rec.Code != 400 {
			t.Errorf("POST %s: %d", bad, rec.Code)
		}
		if rec := getAs(t, p.handler(), bad, c); rec.Code != 400 {
			t.Errorf("GET %s: %d", bad, rec.Code)
		}
	}
	if testCalls != 0 {
		t.Fatal("Run called for a hostile ID")
	}
}

func TestParseAmount(t *testing.T) {
	for s, want := range map[string]int64{"1000": 1000, "1": 1, "1000000000000": 1_000_000_000_000} {
		if v, ok := parseAmount(s); !ok || v != want {
			t.Errorf("%q = %d %v", s, v, ok)
		}
	}
	for _, s := range []string{"1,000", "-5", "1e9", "0", "9999999999999", " 1", "", "1.5", "+5", "１２", "1000000000001"} {
		if _, ok := parseAmount(s); ok {
			t.Errorf("%q accepted", s)
		}
	}
	if hashText("late") != "089001a35679a33ef3db0ca350db9b9a2f0136e0e327577b04b3b98127470961" {
		t.Fatal("hash")
	}
}

type fakeHealth struct {
	heights []peerHeight
	polls   int
	stale   int // calls that did not ask for fresh heights
	onPoll  func(n int)
}

func (f *fakeHealth) orderersUp() (int, int) { return 7, 7 }
func (f *fakeHealth) peerHeights(fresh bool) []peerHeight {
	f.polls++
	if !fresh {
		f.stale++
	}
	if f.onPoll != nil {
		f.onPoll(f.polls)
	}
	return f.heights
}

func TestAwaitPeersGivesUpAfter15s(t *testing.T) {
	p, _, _ := newTestPortal(t)
	clk := &clock{time.Unix(0, 0)}
	p.now = clk.now
	p.sleep = func(d time.Duration) { clk.t = clk.t.Add(d) }
	p.health = &fakeHealth{heights: []peerHeight{{"bppa", 5, true}, {"lged", 9, true}}}
	p.awaitPeers(9) // lged is at 9, not above 9: never reaches
	if got := clk.t.Sub(time.Unix(0, 0)); got < 15*time.Second || got > 16*time.Second {
		t.Fatal("waited", got)
	}
}

func TestAwaitPeersReturnsWhenSyncedAndSkipsDownPeers(t *testing.T) {
	p, _, _ := newTestPortal(t)
	clk := &clock{time.Unix(0, 0)}
	p.now = clk.now
	p.sleep = func(d time.Duration) { clk.t = clk.t.Add(d) }
	h := &fakeHealth{heights: []peerHeight{{"bppa", 5, true}, {"civil", 0, false}}}
	h.onPoll = func(n int) {
		if n == 3 {
			h.heights[0].Height = 10
		}
	}
	p.health = h
	p.awaitPeers(9)
	if h.stale != 0 {
		t.Fatal("awaitPeers must read fresh heights, not the cache")
	}
	if h.polls != 3 || clk.t.Sub(time.Unix(0, 0)) != 2*peerPoll {
		t.Fatal(h.polls, clk.t)
	}
	p.health = nil
	p.awaitPeers(9) // no probe: returns at once
}

func TestClassify(t *testing.T) {
	if _, k := classify(status.Error(codes.Aborted, "x")); k != errChaincode {
		t.Fatal()
	}
	if m, k := classify(errors.New("dial tcp")); k != errUnavailable || m != "" {
		t.Fatal(m, k)
	}
}
