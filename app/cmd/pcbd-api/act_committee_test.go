package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pcbd/internal/opening"
	"pcbd/internal/procure"
	"pcbd/internal/sealed"
)

var tocIdentities = strings.Split(procure.DefaultHolders, ",")

type sealedBid struct {
	bidder, commitment, cid string
	price                   int64
}

// openedTender publishes a tender and fills the fake ledger for every committee member: status OPENED, the registered
// key, and real sealed bids (B001 is a human bidder, B003..B005 are simulated competitors).
func openedTender(t *testing.T, p *portal, gw *fakeGW) (string, []sealedBid) {
	t.Helper()
	id, _ := openTender(t, p, gw)
	b, _ := os.ReadFile(filepath.Join(p.st.root, "shares", id, "public.json"))
	pub, err := opening.ParsePublicKey(b)
	if err != nil {
		t.Fatal(err)
	}
	var bids []sealedBid
	for i, bidder := range []string{"B001", "B003", "B004", "B005"} {
		salt, _ := sealed.NewSalt()
		price := int64(900000 + 10000*i)
		pkg, err := sealed.Encrypt(pub, sealed.Plain{TenderID: id, BidderID: bidder, Price: price, Salt: salt})
		if err != nil {
			t.Fatal(err)
		}
		pj, _ := pkg.Marshal()
		cid, _ := p.ipfs.Add(pj)
		bids = append(bids, sealedBid{bidder, sealed.BidCommitment(id, bidder, price, salt), cid, price})
	}
	args := gw.subs[0].Args
	meta, _ := p.readMeta(id)
	var list []map[string]any
	for _, sb := range bids {
		list = append(list, map[string]any{"bidderID": sb.bidder, "status": "COMMITTED", "commitment": sb.commitment})
	}
	lj, _ := json.Marshal(list)
	for _, who := range tocIdentities {
		gw.data[who+"|GetTender|"+id] = fmt.Sprintf(`{"tenderID":%q,"status":"OPENED","docHash":%q}`, id, args[3])
		gw.data[who+"|GetOpeningKey|"+id] = `{"sha256":"` + meta.KeyHash + `"}`
		gw.data[who+"|ListBids|"+id] = string(lj)
		for _, sb := range bids {
			gw.data[who+"|GetBid|"+id+"|"+sb.bidder] = fmt.Sprintf(`{"commitment":%q,"packageCID":%q,"status":"COMMITTED"}`, sb.commitment, sb.cid)
		}
	}
	return id, bids
}

func TestShareBeforeOpenedRefused(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id, _ := openedTender(t, p, gw)
	gw.data["lged/toc1|GetTender|"+id] = `{"tenderID":"` + id + `","status":"CLOSED"}`
	rec := p.act(t, "lged/toc1", "/act/share/"+id, nil)
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "is CLOSED, opening needs OPENED") {
		t.Fatal(rec.Code, rec.Body)
	}
	if m, _ := filepath.Glob(filepath.Join(p.st.root, "partials", "*")); len(m) != 0 {
		t.Fatal("partials stored before OPENED", m)
	}
	if rec := p.act(t, "bppa/bidder1", "/act/share/"+id, nil); rec.Code != 403 {
		t.Fatal(rec.Code)
	}
}

func TestThirdShareRevealsOnlySimulatedBids(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id, bids := openedTender(t, p, gw)
	for _, who := range []string{"lged/toc1", "acc/toc-acc"} {
		rec := p.act(t, who, "/act/share/"+id, nil)
		if rec.Code != 303 {
			t.Fatal(who, rec.Code, rec.Body)
		}
	}
	if len(submitsOf(gw, "RevealBid")) != 0 {
		t.Fatal("revealed before the threshold")
	}
	if rec := p.act(t, "bcc/toc-bcc", "/act/share/"+id, nil); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body)
	}
	rv := submitsOf(gw, "RevealBid")
	if len(rv) != 3 {
		t.Fatalf("%+v", rv)
	}
	for i, sb := range bids[1:] {
		a := rv[i]
		if a.Identity != "bcc/toc-bcc" || a.Args[0] != id || a.Args[1] != sb.bidder || a.Args[2] != fmt.Sprint(sb.price) || len(a.Args[3]) != 64 {
			t.Errorf("reveal %d: %+v", i, a)
		}
		if got := sealed.BidCommitment(id, sb.bidder, sb.price, a.Args[3]); got != sb.commitment {
			t.Errorf("revealed salt does not open the commitment of %s", sb.bidder)
		}
	}
	for _, c := range rv {
		if c.Args[1] == "B001" {
			t.Fatal("the human bidder's bid must be revealed by that bidder")
		}
	}
	// the human bidder's partials are stored though, and the page says who reveals
	if parts := p.storedPartials(id, "B001"); len(parts) != 3 {
		t.Fatalf("partials of B001: %d", len(parts))
	}
	if m, _ := filepath.Glob(filepath.Join(p.st.root, "partials", id, "B003", "*.json")); len(m) != 3 {
		t.Fatal(m)
	}
	if fi, _ := os.Stat(filepath.Join(p.st.root, "partials", id, "B003", "bcc-toc-bcc.json")); fi == nil || fi.Mode().Perm() != 0o600 {
		t.Fatal("partial file mode", fi)
	}
}

func TestShareSkipsAlreadyRevealedBids(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id, bids := openedTender(t, p, gw)
	for _, who := range tocIdentities {
		gw.data[who+"|GetBid|"+id+"|B003"] = fmt.Sprintf(`{"commitment":%q,"packageCID":%q,"status":"REVEALED"}`, bids[1].commitment, bids[1].cid)
		var list []map[string]any
		_ = json.Unmarshal([]byte(gw.data[who+"|ListBids|"+id]), &list)
		for _, e := range list {
			if e["bidderID"] == "B003" {
				e["status"] = "REVEALED"
			}
		}
		lj, _ := json.Marshal(list)
		gw.data[who+"|ListBids|"+id] = string(lj)
	}
	for _, who := range []string{"lged/toc1", "acc/toc-acc", "bcc/toc-bcc"} {
		p.act(t, who, "/act/share/"+id, nil)
	}
	for _, c := range submitsOf(gw, "RevealBid") {
		if c.Args[1] == "B003" {
			t.Fatal("revealed twice")
		}
	}
	if len(submitsOf(gw, "RevealBid")) != 2 {
		t.Fatal(len(submitsOf(gw, "RevealBid")))
	}
}

func TestShareRefusesCommitmentMismatch(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id, bids := openedTender(t, p, gw)
	for _, who := range tocIdentities {
		gw.data[who+"|GetBid|"+id+"|B004"] = fmt.Sprintf(`{"commitment":%q,"packageCID":%q,"status":"COMMITTED"}`, strings.Repeat("0", 64), bids[2].cid)
	}
	p.act(t, "lged/toc1", "/act/share/"+id, nil)
	p.act(t, "acc/toc-acc", "/act/share/"+id, nil)
	rec := p.act(t, "bcc/toc-bcc", "/act/share/"+id, nil)
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "B004") {
		t.Fatal(rec.Code, rec.Body)
	}
	for _, c := range submitsOf(gw, "RevealBid") {
		if c.Args[1] == "B004" {
			t.Fatal("revealed a bid whose commitment does not match")
		}
	}
}

func TestShareNeedsOwnShareAndRegisteredKey(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id, _ := openedTender(t, p, gw)
	gw.data["cag/toc-cag|GetTender|"+id] = gw.data["lged/toc1|GetTender|"+id]
	os.Remove(filepath.Join(p.st.root, "shares", id, "cag-toc-cag.share.json"))
	if rec := p.act(t, "cag/toc-cag", "/act/share/"+id, nil); rec.Code != 409 {
		t.Fatal(rec.Code, rec.Body)
	}
	gw.data["lged/toc1|GetOpeningKey|"+id] = `{"sha256":"` + strings.Repeat("b", 64) + `"}`
	rec := p.act(t, "lged/toc1", "/act/share/"+id, nil)
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "is not the key registered on chain") {
		t.Fatal(rec.Code, rec.Body)
	}
	if rec := p.act(t, "lged/toc1", "/act/share/T-unknown", nil); rec.Code != 422 && rec.Code != 503 && rec.Code != 404 {
		t.Fatal(rec.Code)
	}
}

func TestEvaluateDefaultsToLowestSecuredPrice(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	gw.data["lged/tec1|ListBids|T1"] = `[{"bidderID":"B001","status":"REVEALED","price":950000,"securityVerified":true},{"bidderID":"B003","status":"REVEALED","price":900000,"securityVerified":true},{"bidderID":"B004","status":"REVEALED","price":800000,"securityVerified":false},{"bidderID":"B005","status":"INVALID","price":1,"securityVerified":true}]`
	if b := getAs(t, p.handler(), "/act/evaluate/T1", p.login(t, "lged/tec1")).Body.String(); !strings.Contains(b, `value="900000"`) {
		t.Fatal(b)
	}
}

func TestEvaluateOpensEstimateAndValidates(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id, _ := openTender(t, p, gw)
	rec := p.act(t, "lged/tec1", "/act/evaluate/"+id, url.Values{"milestones": {"500000, 400000"}, "nonResponsive": {"B004"}})
	if rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body)
	}
	s := gw.subs[len(gw.subs)-1]
	edir, _ := p.estimateDir()
	sec, _ := sealed.LoadSecret(edir, id, procure.EstimateKey)
	if s.Fn != "FinalizeEvaluation" || s.Identity != "lged/tec1" || s.Args[0] != id || s.Args[1] != "1000000" || s.Args[2] != sec.Salt || s.Args[3] != `["B004"]` || s.Args[4] != "[500000,400000]" {
		t.Fatalf("%+v", s)
	}
	for _, bad := range []url.Values{{"milestones": {"1,000"}}, {"milestones": {"5,,6"}}, {"milestones": {"5"}, "nonResponsive": {"../x"}}, {"milestones": {""}}} {
		if rec := p.act(t, "lged/tec1", "/act/evaluate/"+id, bad); rec.Code != 400 {
			t.Errorf("%v: %d", bad, rec.Code)
		}
	}
}

func TestEvaluateRefusesInconsistentEstimateSecret(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	edir, _ := p.estimateDir()
	if err := sealed.SaveSecret(edir, sealed.Secret{TenderID: "T9", BidderID: procure.EstimateKey, Price: 5, Salt: strings.Repeat("a", 64), Commitment: "bad"}, false); err != nil {
		t.Fatal(err)
	}
	if rec := p.act(t, "lged/tec1", "/act/evaluate/T9", url.Values{"milestones": {"5"}}); rec.Code != 409 || len(gw.subs) != 0 {
		t.Fatal(rec.Code, rec.Body)
	}
	if rec := p.act(t, "lged/tec1", "/act/evaluate/T8", url.Values{"milestones": {"5"}}); rec.Code != 409 {
		t.Fatal("no estimate held:", rec.Code)
	}
}

func TestResolveShowsGroundsAndHashesReasons(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	if err := p.st.writeFile("complaints/T1/C-B001-1.txt", []byte("the winner was late <b>")); err != nil {
		t.Fatal(err)
	}
	b := getAs(t, p.handler(), "/act/resolve/T1/C-B001-1", p.login(t, "bppa/panel1")).Body.String()
	if !strings.Contains(b, "the winner was late &lt;b&gt;") {
		t.Fatal(b)
	}
	checkPage(t, b)
	if rec := p.act(t, "bppa/panel1", "/act/resolve/T1/C-B001-1", url.Values{"decision": {"UPHELD"}, "reasons": {"agreed"}}); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body)
	}
	s := gw.subs[0]
	if s.Fn != "ResolveComplaint" || strings.Join(s.Args, "|") != "T1|C-B001-1|UPHELD|"+hashText("agreed") {
		t.Fatalf("%+v", s)
	}
	if rec := p.act(t, "bppa/panel1", "/act/resolve/T1/C-B001-1", url.Values{"decision": {"MAYBE"}, "reasons": {"x"}}); rec.Code != 400 {
		t.Fatal(rec.Code)
	}
}

func TestMilestoneHashesEvidence(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	if rec := p.act(t, "civil/monitor1", "/act/milestone/T1/1", url.Values{"evidence": {"site visit"}}); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body)
	}
	s := gw.subs[0]
	if s.Identity != "civil/monitor1" || strings.Join(s.Args, "|") != "T1|1|"+hashText("site visit") {
		t.Fatalf("%+v", s)
	}
	if rec := p.act(t, "lged/eng1", "/act/milestone/T1/x", url.Values{"evidence": {"e"}}); rec.Code != 400 {
		t.Fatal(rec.Code)
	}
	if rec := p.act(t, "lged/toc1", "/act/approve-opening/T1", nil); rec.Code != 303 || gw.subs[len(gw.subs)-1].Fn != "ApproveOpening" {
		t.Fatal(rec.Code)
	}
	if rec := p.act(t, "lged/hope1", "/act/approve-award/T1", nil); rec.Code != 303 || gw.subs[len(gw.subs)-1].Fn != "ApproveAward" {
		t.Fatal(rec.Code)
	}
}
