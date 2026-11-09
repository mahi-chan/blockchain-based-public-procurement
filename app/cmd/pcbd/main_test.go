package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pcbd/internal/sealed"
)

type call struct {
	submit bool
	fn     string
	args   []string
}

type fakeLedger struct {
	calls      []call
	results    map[string]string
	errs       map[string]error
	closed     bool
	orgs       []string
	idempotent []string
}

func (f *fakeLedger) rec(submit bool, fn string, args []string) ([]byte, error) {
	f.calls = append(f.calls, call{submit, fn, args})
	if e := f.errs[fn]; e != nil {
		return nil, e
	}
	return []byte(f.results[fn]), nil
}
func (f *fakeLedger) Submit(fn string, args ...string) ([]byte, error) { return f.rec(true, fn, args) }
func (f *fakeLedger) SubmitIdempotent(fn string, args ...string) ([]byte, error) {
	f.idempotent = append(f.idempotent, fn)
	return f.rec(true, fn, args)
}
func (f *fakeLedger) SubmitWithOrgs(orgs []string, fn string, args ...string) ([]byte, error) {
	f.orgs = orgs
	return f.rec(true, fn, args)
}
func (f *fakeLedger) Evaluate(fn string, args ...string) ([]byte, error) {
	return f.rec(false, fn, args)
}
func (f *fakeLedger) Close() { f.closed = true }

type harness struct {
	t       *testing.T
	ledger  *fakeLedger
	secrets string
	user    string // user passed to connect
	attrs   map[string]string
	env     map[string]string
	store   *fakeStore
	docCID  string // published tender document (set by the keygen test helper)
	docHash string
	stdin   string
}

func newHarness(t *testing.T) *harness {
	return &harness{t: t, ledger: &fakeLedger{results: map[string]string{}, errs: map[string]error{}},
		secrets: filepath.Join(t.TempDir(), "secrets"), attrs: map[string]string{"bidderId": "B001"}, env: map[string]string{}, store: newFakeStore()}
}

// amountFile writes v to a fresh 0600 file.
func (h *harness) amountFile(v string) string {
	p := filepath.Join(h.t.TempDir(), "amount")
	if err := os.WriteFile(p, []byte(v+"\n"), 0o600); err != nil {
		h.t.Fatal(err)
	}
	return p
}

// run executes the CLI. Amounts are never accepted on argv, so for the tests' convenience
// "--price X" / "--estimate X" are turned into a 0600 --price-file / --estimate-file here.
func (h *harness) run(args ...string) (code int, out, errOut string) {
	var o, e bytes.Buffer
	var conv []string
	for i := 0; i < len(args); i++ {
		if (args[i] == "--price" || args[i] == "--estimate") && i+1 < len(args) {
			conv = append(conv, args[i]+"-file", h.amountFile(args[i+1]))
			i++
			continue
		}
		conv = append(conv, args[i])
	}
	args = conv
	d := deps{
		stdin:  strings.NewReader(h.stdin),
		getenv: func(k string) string { return h.env[k] },
		ipfs:   func() blobStore { return h.store },
		connect: func(networkDir, user string) (ledger, error) {
			h.user = user
			return h.ledger, nil
		},
		attribute: func(networkDir, user, name string) (string, error) {
			if v, ok := h.attrs[name]; ok {
				return v, nil
			}
			return "", errors.New("certificate has no attribute " + name)
		},
	}
	code = run(args, &o, &e, d)
	return code, o.String(), e.String()
}

func TestHelpListsSubcommands(t *testing.T) {
	h := newHarness(t)
	for _, arg := range []string{"--help", "-h", "help"} {
		code, out, _ := h.run(arg)
		if code != 0 {
			t.Fatalf("%s exit %d", arg, code)
		}
		for _, sub := range []string{"invoke", "query", "commit-estimate", "commit-bid", "reveal", "verify-bid", "flags", "--network", "--as", "--secrets"} {
			if !strings.Contains(out, sub) {
				t.Errorf("%s: help lacks %q", arg, sub)
			}
		}
	}
}

func TestNoArgsAndUnknownSubcommand(t *testing.T) {
	h := newHarness(t)
	if code, _, e := h.run(); code != 2 || !strings.Contains(e, "Usage") {
		t.Fatalf("no args: code %d err %q", code, e)
	}
	if code, _, e := h.run("--as", "lged/pe1", "frobnicate"); code != 2 || !strings.Contains(e, "unknown command") {
		t.Fatalf("unknown: code %d err %q", code, e)
	}
}

func TestInvokeSubmitsAndPrintsResult(t *testing.T) {
	h := newHarness(t)
	h.ledger.results["RevealBid"] = "REVEALED"
	code, out, _ := h.run("--as", "bppa/bidder1", "--network", "/n", "invoke", "RevealBid", "T1", "B001", "-5", "abc")
	if code != 0 || strings.TrimSpace(out) != "REVEALED" {
		t.Fatalf("code %d out %q", code, out)
	}
	if h.user != "bppa/bidder1" {
		t.Fatalf("user = %q", h.user)
	}
	c := h.ledger.calls[0]
	if !c.submit || c.fn != "RevealBid" || strings.Join(c.args, ",") != "T1,B001,-5,abc" {
		t.Fatalf("call %+v", c)
	}
	if !h.ledger.closed {
		t.Fatal("ledger not closed")
	}
}

func TestInvokeErrorPrintsErrorAndExits1(t *testing.T) {
	h := newHarness(t)
	h.ledger.errs["RegisterBidder"] = errors.New("caller role BIDDER is not REGISTRAR")
	code, out, e := h.run("--as", "bppa/bidder1", "invoke", "RegisterBidder", "X1", "a", "b")
	if code != 1 || out != "" || !strings.HasPrefix(e, "ERROR: ") || !strings.Contains(e, "role") {
		t.Fatalf("code %d out %q err %q", code, out, e)
	}
}

func TestQueryEvaluates(t *testing.T) {
	h := newHarness(t)
	h.ledger.results["GetTender"] = `{"status":"PUBLISHED"}`
	code, out, _ := h.run("--as", "civil/public", "query", "GetTender", "SMOKE-1")
	if code != 0 || strings.TrimSpace(out) != `{"status":"PUBLISHED"}` || h.ledger.calls[0].submit {
		t.Fatalf("code %d out %q calls %+v", code, out, h.ledger.calls)
	}
}

func TestMissingAsFlag(t *testing.T) {
	h := newHarness(t)
	code, _, e := h.run("query", "GetTender", "T")
	if code != 2 || !strings.Contains(e, "--as") {
		t.Fatalf("code %d err %q", code, e)
	}
}

func TestEnvDefaultsForGlobalFlags(t *testing.T) {
	h := newHarness(t)
	h.env["PCBD_AS"] = "civil/public"
	h.env["PCBD_SECRETS"] = h.secrets
	if code, _, e := h.run("query", "GetTender", "T"); code != 0 {
		t.Fatalf("code %d err %q", code, e)
	}
	if h.user != "civil/public" {
		t.Fatalf("user = %q", h.user)
	}
}

func TestCommitBidSavesSecretAndPrintsCommitment(t *testing.T) {
	h := newHarness(t)
	code, out, e := h.run("--as", "bppa/bidder1", "--secrets", h.secrets, "commit-bid", "--tender", "T1", "--price", "950000")
	if code != 0 {
		t.Fatalf("code %d err %q", code, e)
	}
	s, err := sealed.LoadSecret(h.secrets, "T1", "B001")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != s.Commitment || s.Commitment != sealed.BidCommitment("T1", "B001", 950000, s.Salt) {
		t.Fatalf("out %q secret %+v", out, s)
	}
	if strings.Contains(out+e, s.Salt) {
		t.Fatal("salt leaked to output")
	}
	if len(h.ledger.calls) != 0 {
		t.Fatal("commit-bid must not touch the network")
	}
	if h.user != "" {
		t.Fatal("commit-bid must not connect")
	}
}

func TestCommitBidRefusesOverwriteWithoutForce(t *testing.T) {
	h := newHarness(t)
	args := []string{"--as", "bppa/bidder1", "--secrets", h.secrets, "commit-bid", "--tender", "T1", "--price", "950000"}
	if code, _, _ := h.run(args...); code != 0 {
		t.Fatal("first commit failed")
	}
	first, _ := sealed.LoadSecret(h.secrets, "T1", "B001")
	args[len(args)-1] = "100"
	code, _, e := h.run(args...)
	if code != 1 || !strings.Contains(e, "secret already exists") {
		t.Fatalf("code %d err %q", code, e)
	}
	again, _ := sealed.LoadSecret(h.secrets, "T1", "B001")
	if again != first {
		t.Fatal("secret was overwritten")
	}
	if code, _, e := h.run(append(args, "--force")...); code != 0 {
		t.Fatalf("--force failed: %q", e)
	}
	forced, _ := sealed.LoadSecret(h.secrets, "T1", "B001")
	if forced.Price != 100 {
		t.Fatal("--force did not overwrite")
	}
}

func TestCommitBidNeedsBidderAttribute(t *testing.T) {
	h := newHarness(t)
	delete(h.attrs, "bidderId")
	code, _, e := h.run("--as", "lged/pe1", "--secrets", h.secrets, "commit-bid", "--tender", "T1", "--price", "5")
	if code != 1 || !strings.Contains(e, "bidderId") {
		t.Fatalf("code %d err %q", code, e)
	}
}

func TestCommitBidRejectsBadPrice(t *testing.T) {
	h := newHarness(t)
	for _, p := range []string{"0", "-1", "abc", "1000000000000001"} {
		code, _, _ := h.run("--as", "bppa/bidder1", "--secrets", h.secrets, "commit-bid", "--tender", "T1", "--price", p)
		if code == 0 {
			t.Errorf("price %q accepted", p)
		}
	}
}

func TestCommitEstimate(t *testing.T) {
	h := newHarness(t)
	code, out, e := h.run("--as", "lged/pe1", "--secrets", h.secrets, "commit-estimate", "--tender", "T1", "--estimate", "1000000")
	if code != 0 {
		t.Fatalf("code %d err %q", code, e)
	}
	s, err := sealed.LoadSecret(h.secrets, "T1", "ESTIMATE")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != sealed.EstimateCommitment("T1", 1000000, s.Salt) || s.Price != 1000000 {
		t.Fatalf("out %q secret %+v", out, s)
	}
	if code, _, e := h.run("--as", "lged/pe1", "--secrets", h.secrets, "commit-estimate", "--tender", "T1", "--estimate", "5"); code != 1 || !strings.Contains(e, "secret already exists") {
		t.Fatalf("overwrite not refused: %d %q", code, e)
	}
}

func TestRevealUsesStoredSecret(t *testing.T) {
	h := newHarness(t)
	salt := strings.Repeat("ab", 32)
	sec := sealed.Secret{TenderID: "T1", BidderID: "B001", Price: 950000, Salt: salt, Commitment: sealed.BidCommitment("T1", "B001", 950000, salt)}
	if err := sealed.SaveSecret(h.secrets, sec, false); err != nil {
		t.Fatal(err)
	}
	h.ledger.results["RevealBid"] = "INVALID"
	h.ledger.results["GetBid"] = fmt.Sprintf(`{"commitment":%q,"status":"COMMITTED"}`, sec.Commitment)
	code, out, e := h.run("--as", "bppa/bidder1", "--secrets", h.secrets, "reveal", "--tender", "T1")
	if code != 0 || strings.TrimSpace(out) != "INVALID" {
		t.Fatalf("INVALID is a successful outcome (R8): code %d out %q err %q", code, out, e)
	}
	c := h.ledger.calls[1] // GetBid first, then the reveal
	if h.ledger.calls[0].fn != "GetBid" || !c.submit || c.fn != "RevealBid" || strings.Join(c.args, ",") != "T1,B001,950000,"+salt {
		t.Fatalf("calls %+v", h.ledger.calls)
	}
	if len(h.ledger.idempotent) != 1 {
		t.Fatal("RevealBid must be submitted as idempotent (retried on MVCC conflicts)")
	}
	if strings.Contains(out+e, salt) {
		t.Fatal("salt leaked to output")
	}
}

func TestRevealRefusesWhenChainCommitmentDiffers(t *testing.T) {
	h := newHarness(t)
	salt := strings.Repeat("ab", 32)
	sec := sealed.Secret{TenderID: "T1", BidderID: "B001", Price: 950000, Salt: salt, Commitment: sealed.BidCommitment("T1", "B001", 950000, salt)}
	if err := sealed.SaveSecret(h.secrets, sec, false); err != nil {
		t.Fatal(err)
	}
	h.ledger.results["GetBid"] = `{"commitment":"` + strings.Repeat("c", 64) + `","status":"COMMITTED"}`
	code, _, e := h.run("--as", "bppa/bidder1", "--secrets", h.secrets, "reveal", "--tender", "T1")
	if code != 1 || !strings.Contains(e, "does not match the commitment on chain") || len(submits(h, "RevealBid")) != 0 {
		t.Fatalf("code %d err %q", code, e)
	}
	h.ledger.errs["GetBid"] = errors.New("peer down")
	if code, _, e = h.run("--as", "bppa/bidder1", "--secrets", h.secrets, "reveal", "--tender", "T1"); code != 1 || !strings.Contains(e, "peer down") {
		t.Fatalf("code %d err %q", code, e)
	}
	delete(h.ledger.errs, "GetBid")
	h.ledger.results["GetBid"] = "not json"
	if code, _, e = h.run("--as", "bppa/bidder1", "--secrets", h.secrets, "reveal", "--tender", "T1"); code != 1 || !strings.Contains(e, "unexpected GetBid") {
		t.Fatalf("code %d err %q", code, e)
	}
}

func TestAmountsNeverOnArgvAndFileChecks(t *testing.T) {
	h := newHarness(t)
	// the argv forms are gone: the real flag parser rejects them (bypass the test helper's rewrite)
	var o, e bytes.Buffer
	d := deps{getenv: func(string) string { return "" }, attribute: func(_, _, _ string) (string, error) { return "B001", nil }}
	for _, a := range [][]string{
		{"--as", "bppa/bidder1", "--secrets", h.secrets, "commit-bid", "--tender", "T1", "--price", "5"},
		{"--as", "lged/pe1", "--secrets", h.secrets, "commit-estimate", "--tender", "T1", "--estimate", "5"},
	} {
		if code := run(a, &o, &e, d); code != 2 || !strings.Contains(e.String(), "flag provided but not defined") {
			t.Fatalf("%v: code %d err %q", a, code, e.String())
		}
	}
	// a missing flag, a group-readable file and a non-number are refused
	if code, _, e := h.run("--as", "bppa/bidder1", "--secrets", h.secrets, "commit-bid", "--tender", "T1"); code != 2 || !strings.Contains(e, "not accepted on the command line") {
		t.Fatalf("code %d err %q", code, e)
	}
	loose := h.amountFile("5")
	if err := os.Chmod(loose, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, e := h.run("--as", "bppa/bidder1", "--secrets", h.secrets, "commit-bid", "--tender", "T1", "--price-file", loose); code != 1 || !strings.Contains(e, "chmod 600") {
		t.Fatalf("code %d err %q", code, e)
	}
	if code, _, _ := h.run("--as", "bppa/bidder1", "--secrets", h.secrets, "commit-bid", "--tender", "T1", "--price-file", h.amountFile("12x")); code != 2 {
		t.Fatalf("non-number: code %d", code)
	}
	if code, _, _ := h.run("--as", "bppa/bidder1", "--secrets", h.secrets, "commit-bid", "--tender", "T1", "--price-file", filepath.Join(t.TempDir(), "missing")); code != 1 {
		t.Fatalf("missing file: code %d", code)
	}
	if code, _, _ := h.run("--as", "bppa/bidder1", "--secrets", h.secrets, "commit-bid", "--tender", "T1", "--price-file", t.TempDir()); code != 1 {
		t.Fatalf("directory: code %d", code)
	}
}

func TestAmountFromStdin(t *testing.T) {
	h := newHarness(t)
	h.stdin = "950000\n"
	code, out, e := h.run("--as", "bppa/bidder1", "--secrets", h.secrets, "commit-bid", "--tender", "T1", "--price-file", "-")
	if code != 0 || len(strings.TrimSpace(out)) != 64 {
		t.Fatalf("code %d out %q err %q", code, out, e)
	}
	s, err := sealed.LoadSecret(h.secrets, "T1", "B001")
	if err != nil || s.Price != 950000 {
		t.Fatalf("%+v %v", s, err)
	}
	d := deps{getenv: func(string) string { return "" }, attribute: func(_, _, _ string) (string, error) { return "B001", nil }}
	var o, eb bytes.Buffer
	if code := run([]string{"--as", "x/y", "--secrets", h.secrets, "commit-bid", "--tender", "T2", "--price-file", "-"}, &o, &eb, d); code != 2 {
		t.Fatalf("nil stdin: code %d", code)
	}
}

func TestRevealWithoutSecret(t *testing.T) {
	h := newHarness(t)
	code, _, e := h.run("--as", "bppa/bidder1", "--secrets", h.secrets, "reveal", "--tender", "T1")
	if code != 1 || !strings.Contains(e, "no secret") {
		t.Fatalf("code %d err %q", code, e)
	}
}

func TestVerifyBid(t *testing.T) {
	h := newHarness(t)
	h.ledger.results["GetInclusionProof"] = `{"steps":[]}`
	h.ledger.results["VerifyInclusion"] = "true"
	code, out, _ := h.run("--as", "civil/public", "verify-bid", "--tender", "T1", "--commitment", "abc")
	if code != 0 || strings.TrimSpace(out) != "included: true" {
		t.Fatalf("code %d out %q", code, out)
	}
	if got := h.ledger.calls[1]; got.fn != "VerifyInclusion" || strings.Join(got.args, "|") != `T1|abc|{"steps":[]}` {
		t.Fatalf("second call %+v", got)
	}
	h.ledger.results["VerifyInclusion"] = "false"
	if _, out, _ := h.run("--as", "civil/public", "verify-bid", "--tender", "T1", "--commitment", "abc"); strings.TrimSpace(out) != "included: false" {
		t.Fatalf("out %q", out)
	}
}

func TestVerifyBidNotInSeal(t *testing.T) {
	h := newHarness(t)
	h.ledger.errs["GetInclusionProof"] = errors.New("commitment not in the seal of tender T1")
	code, out, _ := h.run("--as", "civil/public", "verify-bid", "--tender", "T1", "--commitment", "abc")
	if code != 0 || strings.TrimSpace(out) != "included: false" {
		t.Fatalf("code %d out %q", code, out)
	}
	h.ledger.errs["GetInclusionProof"] = errors.New("cannot reach the Fabric peer")
	if code, _, _ := h.run("--as", "civil/public", "verify-bid", "--tender", "T1", "--commitment", "abc"); code != 1 {
		t.Fatalf("other errors must fail, code %d", code)
	}
}

func TestFlagsPrintsOneLinePerFlag(t *testing.T) {
	h := newHarness(t)
	h.ledger.results["ListFlags"] = `[{"code":"ABNORMALLY_LOW","subject":"B003","detail":"price 700000 < 80% of estimate"},{"code":"SINGLE_BID","subject":"DEMO-B","detail":"only one bid"}]`
	code, out, e := h.run("--as", "civil/public", "flags", "DEMO-A")
	if code != 0 {
		t.Fatalf("code %d err %q", code, e)
	}
	want := "ABNORMALLY_LOW B003 price 700000 < 80% of estimate\nSINGLE_BID DEMO-B only one bid\n"
	if out != want {
		t.Fatalf("got %q", out)
	}
	h.ledger.results["ListFlags"] = `[]`
	if _, out, _ := h.run("--as", "civil/public", "flags", "DEMO-A"); out != "" {
		t.Fatalf("empty list should print nothing, got %q", out)
	}
}

func TestSecretFilesNotWorldReadable(t *testing.T) {
	h := newHarness(t)
	h.run("--as", "bppa/bidder1", "--secrets", h.secrets, "commit-bid", "--tender", "T1", "--price", "9")
	entries, err := os.ReadDir(h.secrets)
	if err != nil || len(entries) != 1 {
		t.Fatalf("%v %v", err, entries)
	}
	st, err := os.Stat(filepath.Join(h.secrets, entries[0].Name()))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", err, st)
	}
}

func TestInvokeEndorsersForcesOrgs(t *testing.T) {
	h := newHarness(t)
	for _, form := range [][]string{{"--endorsers", "lged,bppa,bcc"}, {"--endorsers=lged,bppa,bcc"}} {
		h.ledger.orgs = nil
		args := append([]string{"--as", "lged/pe1", "invoke"}, form...)
		args = append(args, "AmendTender", "T1", "h")
		if code, _, e := h.run(args...); code != 0 {
			t.Fatalf("%v: code %d err %q", form, code, e)
		}
		if strings.Join(h.ledger.orgs, ",") != "lged,bppa,bcc" {
			t.Fatalf("%v: orgs = %v", form, h.ledger.orgs)
		}
		last := h.ledger.calls[len(h.ledger.calls)-1]
		if last.fn != "AmendTender" || strings.Join(last.args, ",") != "T1,h" {
			t.Fatalf("call %+v", last)
		}
	}
	if code, _, e := h.run("--as", "lged/pe1", "invoke", "--endorsers"); code != 2 {
		t.Fatalf("missing list: code %d err %q", code, e)
	}
	if code, _, _ := h.run("--as", "lged/pe1", "invoke", "--endorsers", "lged"); code != 2 {
		t.Fatal("missing function name accepted")
	}
}

func TestRevealRefusesInconsistentSecret(t *testing.T) {
	h := newHarness(t)
	salt := strings.Repeat("ab", 32)
	sec := sealed.Secret{TenderID: "T1", BidderID: "B001", Price: 950000, Salt: salt, Commitment: sealed.BidCommitment("T1", "B001", 951000, salt)}
	if err := sealed.SaveSecret(h.secrets, sec, false); err != nil {
		t.Fatal(err)
	}
	code, _, e := h.run("--as", "bppa/bidder1", "--secrets", h.secrets, "reveal", "--tender", "T1")
	if code != 1 || !strings.Contains(e, "inconsistent") {
		t.Fatalf("code %d err %q", code, e)
	}
	if len(h.ledger.calls) != 0 || h.user != "" {
		t.Fatal("an inconsistent reveal must not reach the network")
	}
}

func TestFinalizeEvaluationUsesEstimateSecret(t *testing.T) {
	h := newHarness(t)
	if code, _, e := h.run("--as", "lged/pe1", "--secrets", h.secrets, "commit-estimate", "--tender", "T1", "--estimate", "1000000"); code != 0 {
		t.Fatal(e)
	}
	sec, _ := sealed.LoadSecret(h.secrets, "T1", "ESTIMATE")
	code, out, e := h.run("--as", "lged/tec1", "--secrets", h.secrets, "finalize-evaluation", "--tender", "T1", "--milestones", "600000,400000", "--non-responsive", "B004, B005")
	if code != 0 {
		t.Fatalf("code %d err %q", code, e)
	}
	c := h.ledger.calls[0]
	if !c.submit || c.fn != "FinalizeEvaluation" || strings.Join(c.args, "|") != `T1|1000000|`+sec.Salt+`|["B004","B005"]|[600000,400000]` {
		t.Fatalf("call %+v", c)
	}
	if strings.Contains(out+e, sec.Salt) {
		t.Fatal("salt leaked to output")
	}
	h.run("--as", "lged/tec1", "--secrets", h.secrets, "finalize-evaluation", "--tender", "T1", "--milestones", "1")
	if got := h.ledger.calls[1].args[3]; got != "[]" {
		t.Fatalf("empty list should be [], got %q", got)
	}
	h.run("--as", "lged/tec1", "--secrets", h.secrets, "finalize-evaluation", "--tender", "T1", "--milestones", "1", "--endorsers", "lged,bppa,cag")
	if strings.Join(h.ledger.orgs, ",") != "lged,bppa,cag" {
		t.Fatalf("orgs %v", h.ledger.orgs)
	}
}

func TestFinalizeEvaluationNeedsMilestoneSchedule(t *testing.T) {
	h := newHarness(t)
	if code, _, e := h.run("--as", "lged/pe1", "--secrets", h.secrets, "commit-estimate", "--tender", "T1", "--estimate", "1000000"); code != 0 {
		t.Fatal(e)
	}
	for _, ms := range []string{"", "x", "1,,y"} {
		args := []string{"--as", "lged/tec1", "--secrets", h.secrets, "finalize-evaluation", "--tender", "T1"}
		if ms != "" {
			args = append(args, "--milestones", ms)
		}
		if code, _, e := h.run(args...); code != 2 || !strings.Contains(e, "milestones") || len(h.ledger.calls) != 0 {
			t.Fatalf("milestones %q: code %d err %q", ms, code, e)
		}
	}
}

func TestFinalizeEvaluationWithoutSecret(t *testing.T) {
	h := newHarness(t)
	code, _, e := h.run("--as", "lged/tec1", "--secrets", h.secrets, "finalize-evaluation", "--tender", "T1")
	if code != 1 || !strings.Contains(e, "no secret") || len(h.ledger.calls) != 0 {
		t.Fatalf("code %d err %q", code, e)
	}
}

func TestNotInSealMessageMatchesChaincode(t *testing.T) {
	src, err := os.ReadFile("../../../chaincode/contract.go")
	if err != nil {
		t.Skip("chaincode source not available: ", err)
	}
	if !strings.Contains(string(src), `"commitment not in the seal of tender`) {
		t.Fatal("chaincode GetInclusionProof message changed; update notInSealMsg in cmd/pcbd/main.go")
	}
}

func TestSplitList(t *testing.T) {
	if got := splitList(" a, b ,,c,"); strings.Join(got, "|") != "a|b|c" {
		t.Fatalf("%q", got)
	}
	if got := splitList(""); got == nil || len(got) != 0 {
		t.Fatalf("%#v", got)
	}
}
