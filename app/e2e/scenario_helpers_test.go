//go:build integration

package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/hyperledger/fabric-protos-go-apiv2/common"
	"google.golang.org/protobuf/proto"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pcbd/internal/fabric"
	"pcbd/internal/sealed"
)

// The deployed chaincode is the demotime build: one "day" is 5 s, SkewGrace 2 s, RevealWindow 180 s.
const (
	day          = 5
	grace        = 2
	revealWindow = 180
)

// env shares one Fabric gateway session per user between the scenario tests (sessions are goroutine safe).
type env struct {
	root string
	mu   sync.Mutex
	sess map[string]*fabric.Session
}

func newEnv(t *testing.T, root string) *env {
	e := &env{root: root, sess: map[string]*fabric.Session{}}
	t.Cleanup(func() {
		for _, s := range e.sess {
			s.Close()
		}
	})
	return e
}

func (e *env) as(t *testing.T, user string) *fabric.Session { return e.session(t, user, "") }

// session returns the cached session of user on the chaincode (empty: the default procurechain).
func (e *env) session(t *testing.T, user, chaincode string) *fabric.Session {
	t.Helper()
	key := user + "|" + chaincode
	e.mu.Lock()
	defer e.mu.Unlock()
	if s, ok := e.sess[key]; ok {
		return s
	}
	cfg, err := fabric.ConfigFromEnv(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	cfg.NetworkDir, cfg.User = filepath.Join(e.root, "network"), user
	if chaincode != "" {
		cfg.Chaincode = chaincode
	}
	s, err := fabric.ConnectConfig(cfg)
	if err != nil {
		t.Fatalf("connect as %s: %v", user, err)
	}
	e.sess[key] = s
	return s
}

// tx submits as user and fails the test on error. SubmitIdempotent re-endorses after an MVCC or phantom read
// conflict (nothing was written then), so parallel tests do not flake on a shared key such as BIDDER.
func (e *env) tx(t *testing.T, user, fn string, args ...string) string {
	t.Helper()
	out, err := e.as(t, user).SubmitIdempotent(fn, args...)
	if err != nil {
		t.Fatalf("%s as %s %v: %s", fn, user, args, fabric.ErrorMessage(err))
	}
	e.sync(t, user)
	return string(out)
}

// txFail submits as user and requires an error whose message contains want.
func (e *env) txFail(t *testing.T, want, user, fn string, args ...string) {
	t.Helper()
	var err error
	for n := 0; n < 3; n++ { // a read conflict says nothing about the call: submit again
		if _, err = e.as(t, user).Submit(fn, args...); err == nil || !strings.Contains(fabric.ErrorMessage(err), "_READ_CONFLICT") {
			break
		}
	}
	mustFail(t, err, want, fn)
}

// peerUsers is the org admin of every organisation that runs a peer (its gateway is that org's own peer). Channel
// Readers are limited to peers and admins (D2), so qscc answers admins only.
var peerUsers = []string{"bppa/Admin", "bcc/Admin", "cag/Admin", "acc/Admin", "civil/Admin", "lged/Admin"}

// height is the ledger height of the identity's gateway peer (qscc GetChainInfo).
func (e *env) height(t *testing.T, user string) uint64 {
	t.Helper()
	out, err := e.session(t, user, "qscc").Evaluate("GetChainInfo", "procurement")
	if err != nil {
		t.Fatalf("qscc GetChainInfo as %s: %s", user, fabric.ErrorMessage(err))
	}
	var info common.BlockchainInfo
	if err := proto.Unmarshal(out, &info); err != nil {
		t.Fatal(err)
	}
	return info.Height
}

// sync waits until every peer has committed the block of the transaction user just submitted. A submit returns when
// the submitter's own gateway peer has the block; the next actor may go through another org's peer, which lags by a
// moment (scripts/demo.sh await_status has the same wait). Orgs without a peer (bb, finance) use BPPA's.
func (e *env) sync(t *testing.T, user string) {
	t.Helper()
	org, _, _ := fabric.ParseIdentity(user)
	own := peerUsers[0]
	for _, u := range peerUsers {
		if strings.HasPrefix(u, org.Key+"/") {
			own = u
		}
	}
	want := e.height(t, own)
	eventually(t, "peers reach block height "+strconv.FormatUint(want, 10), func() error {
		for _, u := range peerUsers {
			if h := e.height(t, u); h < want {
				return fmt.Errorf("%s peer is at height %d", u, h)
			}
		}
		return nil
	})
}

func mustFail(t *testing.T, err error, substr, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s succeeded, want an error containing %q", what, substr)
	}
	if msg := fabric.ErrorMessage(err); !strings.Contains(msg, substr) {
		t.Fatalf("%s: error %q does not contain %q", what, msg, substr)
	}
}

// eventually polls f every 500 ms for 40 s: a read through another organisation's peer may lag the commit.
func eventually(t *testing.T, what string, f func() error) {
	t.Helper()
	deadline := time.Now().Add(40 * time.Second)
	for {
		err := f()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: %v", what, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func (e *env) query(t *testing.T, user, fn string, args ...string) ([]byte, error) {
	t.Helper()
	return e.as(t, user).Evaluate(fn, args...)
}

type tenderView struct {
	Status           string `json:"status"`
	WinnerBidderID   string `json:"winnerBidderID"`
	WinningPrice     int64  `json:"winningPrice"`
	Version          int    `json:"version"`
	StandstillEndsAt int64  `json:"standstillEndsAt"`
	AwardedAt        int64  `json:"awardedAt"`
}

func (e *env) tender(t *testing.T, id string) tenderView {
	t.Helper()
	out, err := e.query(t, "civil/public", "GetTender", id)
	if err != nil {
		t.Fatalf("GetTender %s: %s", id, fabric.ErrorMessage(err))
	}
	var v tenderView
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatalf("GetTender %s: %v", id, err)
	}
	return v
}

// waitTender waits until the tender has the status and returns its view.
func (e *env) waitTender(t *testing.T, id, status string) tenderView {
	t.Helper()
	var v tenderView
	eventually(t, "tender "+id+" status "+status, func() error {
		out, err := e.query(t, "civil/public", "GetTender", id)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(out, &v); err != nil {
			return err
		}
		if v.Status != status {
			return fmt.Errorf("status is %s", v.Status)
		}
		return nil
	})
	return v
}

type flag struct{ Code, Subject, Detail string }

func (e *env) flags(t *testing.T, id string) []flag {
	t.Helper()
	out, err := e.query(t, "civil/public", "ListFlags", id)
	if err != nil {
		t.Fatalf("ListFlags %s: %s", id, fabric.ErrorMessage(err))
	}
	var fl []flag
	if err := json.Unmarshal(out, &fl); err != nil {
		t.Fatalf("ListFlags %s: %v", id, err)
	}
	return fl
}

// waitFlag waits for a flag with the code (and the subject, unless empty).
func (e *env) waitFlag(t *testing.T, id, code, subject string) {
	t.Helper()
	eventually(t, "flag "+code+" on "+id, func() error {
		out, err := e.query(t, "civil/public", "ListFlags", id)
		if err != nil {
			return err
		}
		var fl []flag
		if err := json.Unmarshal(out, &fl); err != nil {
			return err
		}
		for _, f := range fl {
			if f.Code == code && (subject == "" || f.Subject == subject) {
				return nil
			}
		}
		return fmt.Errorf("flags are %v", fl)
	})
}

type bidView struct {
	BidderID   string `json:"bidderID"`
	Commitment string `json:"commitment"`
	Status     string `json:"status"`
	Price      int64  `json:"price"`
	PackageCID string `json:"packageCID"`
}

// waitBid waits for the bid to have the status (read as an oversight identity: bids are redacted before OPENED).
func (e *env) waitBid(t *testing.T, id, bidder, status string) {
	t.Helper()
	eventually(t, "bid "+bidder+" of "+id+" status "+status, func() error {
		out, err := e.query(t, "cag/auditor1", "GetBid", id, bidder)
		if err != nil {
			return err
		}
		var b bidView
		if err := json.Unmarshal(out, &b); err != nil {
			return err
		}
		if b.Status != status {
			return fmt.Errorf("status is %s", b.Status)
		}
		return nil
	})
}

func (e *env) waitMilestone(t *testing.T, id string, n int, status string) {
	t.Helper()
	eventually(t, "milestone of "+id+" status "+status, func() error {
		out, err := e.query(t, "civil/public", "GetMilestone", id, strconv.Itoa(n))
		if err != nil {
			return err
		}
		var m struct {
			Status string `json:"status"`
			Amount int64  `json:"amount"`
		}
		if err := json.Unmarshal(out, &m); err != nil {
			return err
		}
		if m.Status != status {
			return fmt.Errorf("status is %s", m.Status)
		}
		return nil
	})
}

var idSeq atomic.Int64

// uid is a tender ID no other test (or earlier run on a reused network) has used.
func uid(tag string) string {
	return fmt.Sprintf("E2E-%s-%d-%d", tag, time.Now().UnixNano()/1e6%1e10, idSeq.Add(1))
}

// waitUntil sleeps until the wall clock is strictly past unix.
func waitUntil(unix int64) {
	for time.Now().Unix() <= unix {
		time.Sleep(500 * time.Millisecond)
	}
}

// waitPast waits for a deadline plus the clock-skew grace that state-advancing calls need.
func waitPast(unix int64) { waitUntil(unix + grace) }

type tend struct {
	id               string
	est              int64
	salt             string
	closing, opening int64
}

// sha is the hex SHA-256 of s, a stand-in for document, reason and evidence hashes.
func sha(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// publish publishes an RFQ (bid security 10000) closing in closeIn seconds and registers a placeholder opening
// key hash, which SubmitBid requires.
func (e *env) publish(t *testing.T, tag string, minBidders int, estimate, closeIn int64) *tend {
	t.Helper()
	td := e.publishKey(t, tag, minBidders, estimate, closeIn, "")
	e.tx(t, "bppa/registrar1", "RegisterOpeningKey", td.id, sha("key-"+td.id))
	return td
}

// publishKey publishes without an opening key; keyHash (if not empty) is registered.
func (e *env) publishKey(t *testing.T, tag string, minBidders int, estimate, closeIn int64, keyHash string) *tend {
	t.Helper()
	salt, err := sealed.NewSalt()
	if err != nil {
		t.Fatal(err)
	}
	td := &tend{id: uid(tag), est: estimate, salt: salt}
	td.closing = time.Now().Unix() + closeIn // computed right before the submit: the minimum period is checked against the tx time
	td.opening = td.closing + day
	e.tx(t, "lged/pe1", "PublishTender", td.id, "e2e "+td.id, "RFQ", sha("doc-"+td.id),
		sealed.EstimateCommitment(td.id, estimate, salt), "10000", strconv.Itoa(minBidders),
		strconv.FormatInt(td.closing, 10), strconv.FormatInt(td.opening, 10))
	if keyHash != "" {
		e.tx(t, "bppa/registrar1", "RegisterOpeningKey", td.id, keyHash)
	}
	return td
}

type bidr struct {
	user, id        string
	price           int64
	secured, reveal bool
	salt, commit    string
}

// newBidr is a demo bidder (bppa/bidderN is B00N).
func newBidr(user string, price int64, secured, reveal bool) *bidr {
	return &bidr{user: user, id: "B00" + user[len(user)-1:], price: price, secured: secured, reveal: reveal}
}

func (b *bidr) prepare(t *testing.T, td *tend) {
	t.Helper()
	salt, err := sealed.NewSalt()
	if err != nil {
		t.Fatal(err)
	}
	b.salt, b.commit = salt, sealed.BidCommitment(td.id, b.id, b.price, salt)
}

func (e *env) bid(t *testing.T, td *tend, b *bidr) {
	t.Helper()
	b.prepare(t, td)
	e.tx(t, b.user, "SubmitBid", td.id, b.commit, "ipfs://e2e/"+td.id+"/"+b.id)
}

func (e *env) security(t *testing.T, td *tend, bidderID string) {
	t.Helper()
	e.tx(t, "bb/bank1", "RecordBidSecurity", td.id, bidderID, "BG-"+td.id+"-"+bidderID, "10000", strconv.FormatInt(td.closing+121*day, 10))
}

func (e *env) placeBids(t *testing.T, td *tend, bs ...*bidr) {
	t.Helper()
	for _, b := range bs {
		e.bid(t, td, b)
		if b.secured {
			e.security(t, td, b.id)
		}
	}
}

func (e *env) closeTender(t *testing.T, td *tend) {
	t.Helper()
	waitPast(td.closing)
	e.tx(t, "civil/public", "CloseTender", td.id)
}

// open waits for the opening time and collects the three approvals (PE, BPPA, CAG).
func (e *env) open(t *testing.T, td *tend) {
	t.Helper()
	waitPast(td.opening)
	for _, u := range []string{"lged/toc1", "bppa/toc-bppa", "cag/toc-cag"} {
		e.tx(t, u, "ApproveOpening", td.id)
	}
	e.waitTender(t, td.id, "OPENED")
}

func (e *env) reveals(t *testing.T, td *tend, bs ...*bidr) {
	t.Helper()
	for _, b := range bs {
		if b.reveal {
			if got := e.tx(t, b.user, "RevealBid", td.id, b.id, strconv.FormatInt(b.price, 10), b.salt); got != "REVEALED" {
				t.Fatalf("reveal of %s on %s returned %q", b.id, td.id, got)
			}
		}
	}
}

// evaluate is FinalizeEvaluation by the TEC chair with the payment schedule (none when no bid can win).
func (e *env) evaluate(t *testing.T, td *tend, milestones ...int64) {
	t.Helper()
	if milestones == nil {
		milestones = []int64{}
	}
	ms, _ := json.Marshal(milestones)
	e.tx(t, "lged/tec1", "FinalizeEvaluation", td.id, strconv.FormatInt(td.est, 10), td.salt, "[]", string(ms))
}

// toProposed runs a tender from bids to AWARD_PROPOSED (the standstill period is running).
func (e *env) toProposed(t *testing.T, td *tend, milestones []int64, bs ...*bidr) tenderView {
	t.Helper()
	e.placeBids(t, td, bs...)
	e.closeTender(t, td)
	e.open(t, td)
	e.reveals(t, td, bs...)
	e.evaluate(t, td, milestones...)
	e.waitTender(t, td.id, "EVALUATED")
	e.tx(t, "lged/hope1", "ApproveAward", td.id)
	return e.waitTender(t, td.id, "AWARD_PROPOSED")
}

func (e *env) toAwarded(t *testing.T, td *tend, milestones []int64, bs ...*bidr) tenderView {
	t.Helper()
	v := e.toProposed(t, td, milestones, bs...)
	waitPast(v.StandstillEndsAt)
	e.tx(t, "civil/public", "FinalizeAward", td.id)
	return e.waitTender(t, td.id, "AWARDED")
}

// toContracted adds the bank's performance security. It writes the AWARD key, so the endorsers are named (as the
// bank oracle does in the demo): PE, BPPA and CAG.
func (e *env) toContracted(t *testing.T, td *tend, milestones []int64, bs ...*bidr) tenderView {
	t.Helper()
	v := e.toAwarded(t, td, milestones, bs...)
	if err := e.perfSecurity(t, td, "PS-"+td.id); err != nil {
		t.Fatalf("RecordPerformanceSecurity: %s", fabric.ErrorMessage(err))
	}
	e.waitTender(t, td.id, "CONTRACTED")
	return v
}

// approveMilestone is the two approvals: ENGINEER of the PE and MONITOR of CivilMSP.
func (e *env) approveMilestone(t *testing.T, td *tend, n int) {
	t.Helper()
	ev := sha(fmt.Sprintf("evidence-%s-%d", td.id, n))
	e.tx(t, "lged/eng1", "ApproveMilestone", td.id, strconv.Itoa(n), ev)
	e.tx(t, "civil/monitor1", "ApproveMilestone", td.id, strconv.Itoa(n), ev)
	e.waitMilestone(t, td.id, n, "APPROVED")
}

func (e *env) pay(t *testing.T, td *tend, n int) {
	t.Helper()
	e.tx(t, "finance/ibas1", "RecordPayment", td.id, strconv.Itoa(n), fmt.Sprintf("IBAS-%s-%d.%s", td.id, n, sha(td.id)))
}

// threeBidders returns bids 900000, 1000000 and 1050000 against an estimate of 1000000: no price flag.
func threeBidders() []*bidr {
	return []*bidr{newBidr("bppa/bidder1", 900000, true, true), newBidr("bppa/bidder2", 1000000, true, true), newBidr("bppa/bidder3", 1050000, true, true)}
}

// perfSecurity is the bank's RecordPerformanceSecurity; it writes the AWARD key, so the endorsers are named (as the
// bank oracle does in the demo): PE, BPPA and CAG. It returns the error so a test can expect a late refusal.
func (e *env) perfSecurity(t *testing.T, td *tend, ref string) error {
	t.Helper()
	_, err := e.as(t, "bb/bank1").SubmitWithOrgs([]string{"lged", "bppa", "cag"}, "RecordPerformanceSecurity", td.id, ref, "10000")
	if err == nil {
		e.sync(t, "bb/bank1")
	}
	return err
}
