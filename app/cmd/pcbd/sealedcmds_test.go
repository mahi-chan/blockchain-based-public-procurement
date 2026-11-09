package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pcbd/internal/opening"
	"pcbd/internal/sealed"
)

type fakeStore struct {
	objs   map[string][]byte
	adds   int
	addErr error
	catErr error
}

func newFakeStore() *fakeStore { return &fakeStore{objs: map[string][]byte{}} }

func (f *fakeStore) Add(b []byte) (string, error) {
	if f.addErr != nil {
		return "", f.addErr
	}
	f.adds++
	sum := sha256.Sum256(b)
	cid := "bafy" + hex.EncodeToString(sum[:])[:40]
	f.objs[cid] = append([]byte(nil), b...)
	return cid, nil
}

func (f *fakeStore) Cat(cid string) ([]byte, error) {
	if f.catErr != nil {
		return nil, f.catErr
	}
	b, ok := f.objs[cid]
	if !ok {
		return nil, errors.New("not found: " + cid)
	}
	return b, nil
}

const holderList = defaultHolders

// keygen runs `opening keygen` for tender and returns the output directory.
func keygen(t *testing.T, h *harness, tender string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "shares")
	code, so, se := h.run("opening", "keygen", "--tender", tender, "--holders", holderList, "--out", out)
	if code != 0 {
		t.Fatalf("keygen: %d %s %s", code, so, se)
	}
	// publish the tender document and let the fake chain hold its hash
	code, so, se = h.run("tender", "doc", "--tender", tender, "--title", "Road", "--method", "RFQ", "--opening-pub", filepath.Join(out, "public.json"))
	if code != 0 {
		t.Fatalf("tender doc: %d %s %s", code, so, se)
	}
	for _, l := range strings.Split(so, "\n") {
		if v, ok := strings.CutPrefix(l, "cid="); ok {
			h.docCID = v
		}
		if v, ok := strings.CutPrefix(l, "docHash="); ok {
			h.docHash = v
		}
	}
	setStatus(h, "PUBLISHED")
	setRegisteredKey(t, h, filepath.Join(out, "public.json"))
	return out
}

// setRegisteredKey makes the fake chain hold the registered hash of the given public.json.
func setRegisteredKey(t *testing.T, h *harness, pubFile string) {
	t.Helper()
	b, err := os.ReadFile(pubFile)
	if err != nil {
		t.Fatal(err)
	}
	k, err := opening.ParsePublicKey(b)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := opening.KeyHash(k)
	if err != nil {
		t.Fatal(err)
	}
	h.ledger.results["GetOpeningKey"] = fmt.Sprintf(`{"sha256":%q}`, hash)
}

// setStatus makes the fake chain report the tender in the given status, with the published docHash.
func setStatus(h *harness, status string) {
	h.ledger.results["GetTender"] = fmt.Sprintf(`{"status":%q,"docHash":%q}`, status, h.docHash)
}

func shareFile(dir, holder string) string {
	return filepath.Join(dir, strings.Replace(holder, "/", "-", 1)+".share.json")
}

func TestKeygenWritesPrivateSharesWithoutIdentity(t *testing.T) {
	h := newSealedHarness(t)
	out := filepath.Join(t.TempDir(), "shares")
	code, so, se := h.run("opening", "keygen", "--tender", "T1", "--holders", holderList, "--out", out)
	if code != 0 {
		t.Fatalf("exit %d: %s %s", code, so, se) // no --as given
	}
	if h.user != "" {
		t.Error("keygen must not connect to the network")
	}
	ents, _ := os.ReadDir(out)
	if len(ents) != 6 {
		t.Fatalf("want public.json + 5 shares, got %d files", len(ents))
	}
	for _, e := range ents {
		st, _ := e.Info()
		if st.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v", e.Name(), st.Mode().Perm())
		}
	}
	if sd, _ := os.Stat(out); sd.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", sd.Mode().Perm())
	}
	raw, _ := os.ReadFile(shareFile(out, "cag/toc-cag"))
	var s map[string]any
	_ = json.Unmarshal(raw, &s)
	scalar, _ := s["scalar"].(string)
	if len(scalar) != 64 {
		t.Fatalf("share file lacks the scalar: %s", raw)
	}
	if strings.Contains(so+se, scalar) {
		t.Error("keygen printed a share scalar")
	}
}

func TestKeygenRefusesToOverwriteWithoutForce(t *testing.T) {
	h := newSealedHarness(t)
	out := keygen(t, h, "T1")
	before, _ := os.ReadFile(shareFile(out, "lged/toc1"))
	code, _, se := h.run("opening", "keygen", "--tender", "T1", "--holders", holderList, "--out", out)
	if code != 1 || !strings.Contains(se, "already exists") {
		t.Fatalf("exit %d: %s", code, se)
	}
	after, _ := os.ReadFile(shareFile(out, "lged/toc1"))
	if string(before) != string(after) {
		t.Fatal("share was overwritten")
	}
	if code, _, se := h.run("opening", "keygen", "--tender", "T1", "--holders", holderList, "--out", out, "--force"); code != 0 {
		t.Fatalf("--force: %d %s", code, se)
	}
}

func TestKeygenRejectsBadArguments(t *testing.T) {
	h := newSealedHarness(t)
	out := filepath.Join(t.TempDir(), "o")
	cases := [][]string{
		{"--holders", holderList},
		{"--tender", "T1", "--holders", "lged/toc1,bppa/toc-bppa", "--threshold", "3"},
		{"--tender", "T1", "--holders", "lged/toc1,lged/toc2,bppa/toc-bppa,cag/toc-cag,acc/toc-acc"}, // PE + one ally would reach 3
		{"--tender", "T1", "--holders", holderList, "--threshold", "2"},
		{"--tender", "T1", "--holders", "lged/toc1,lged/toc2,lged/toc3,bppa/toc-bppa", "--threshold", "3"},
		{"--tender", "T1", "--holders", "lged/toc1,lged/toc2,lged/toc3", "--threshold", "1"},
		{"--tender", "T1", "--holders", "../etc/passwd,lged/toc2,lged/toc3"},
		{"--tender", "T1", "--holders", "nowhere/toc1,lged/toc2,lged/toc3"},
		{"--tender", "T1", "--holders", "lged/toc1,lged/toc1,lged/toc3"},
	}
	for _, c := range cases {
		args := append([]string{"opening", "keygen", "--out", out}, c...)
		if code, _, _ := h.run(args...); code == 0 {
			t.Errorf("accepted %v", c)
		}
	}
	if code, _, _ := h.run("opening"); code != 2 {
		t.Error("opening without subcommand must be a usage error")
	}
	if code, _, _ := h.run("--as", "lged/toc1", "opening", "bogus"); code != 2 {
		t.Error("unknown subcommand must be a usage error")
	}
}

func TestTenderDocHashesExactBytes(t *testing.T) {
	h := newSealedHarness(t)
	dir := keygen(t, h, "T1")
	code, out, se := h.run("tender", "doc", "--tender", "T1", "--title", "Road", "--method", "RFQ",
		"--opening-pub", filepath.Join(dir, "public.json"), "--attach", "bafyA,bafyB")
	if code != 0 {
		t.Fatalf("%d %s %s", code, out, se)
	}
	var hash, cid string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if v, ok := strings.CutPrefix(l, "docHash="); ok {
			hash = v
		}
		if v, ok := strings.CutPrefix(l, "cid="); ok {
			cid = v
		}
	}
	doc, err := h.store.Cat(cid)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(doc)
	if hash != hex.EncodeToString(sum[:]) || len(hash) != 64 {
		t.Fatalf("docHash %s does not match the stored bytes", hash)
	}
	var d struct {
		Title, Method string
		OpeningKey    struct{ Pub string }
		Attachments   []string
	}
	if err := json.Unmarshal(doc, &d); err != nil || d.Title != "Road" || d.Method != "RFQ" || d.OpeningKey.Pub == "" || len(d.Attachments) != 2 {
		t.Fatalf("doc content: %s (%v)", doc, err)
	}
	if strings.Contains(string(doc), "scalar") {
		t.Error("tender document contains share material")
	}
}

func TestTenderDocRejectsWrongTenderAndBadInput(t *testing.T) {
	h := newSealedHarness(t)
	dir := keygen(t, h, "T1")
	pub := filepath.Join(dir, "public.json")
	if code, _, se := h.run("tender", "doc", "--tender", "T2", "--title", "x", "--method", "RFQ", "--opening-pub", pub); code != 1 || !strings.Contains(se, "not \"T2\"") {
		t.Fatalf("%d %s", code, se)
	}
	if code, _, _ := h.run("tender", "doc", "--tender", "T1"); code != 2 {
		t.Error("missing flags must be a usage error")
	}
	if code, _, _ := h.run("tender", "doc", "--tender", "T1", "--title", "x", "--method", "RFQ", "--opening-pub", filepath.Join(dir, "nope")); code != 1 {
		t.Error("missing pub file must fail")
	}
	h.store.addErr = errors.New("ipfs down")
	if code, _, se := h.run("tender", "doc", "--tender", "T1", "--title", "x", "--method", "RFQ", "--opening-pub", pub); code != 1 || !strings.Contains(se, "ipfs down") {
		t.Fatalf("%d %s", code, se)
	}
	if code, _, _ := h.run("tender"); code != 2 {
		t.Error("tender without doc must be a usage error")
	}
}

// sealBid seals a bid for bidder under pub and returns the secret.
func sealBid(t *testing.T, h *harness, tender, bidder string, price int, pub string) sealed.Secret {
	t.Helper()
	h.attrs["bidderId"] = bidder
	code, out, se := h.run("--as", "bppa/bid-"+bidder, "bid", "seal", "--tender", tender, "--price", fmt.Sprint(price), "--pub", pub, "--doc-cid", h.docCID)
	if code != 0 {
		t.Fatalf("seal: %d %s %s", code, out, se)
	}
	sec, err := sealed.LoadSecret(h.secrets, tender, bidder)
	if err != nil {
		t.Fatal(err)
	}
	return sec
}

func TestBidSealStoresEncryptedPackageAndSecret(t *testing.T) {
	h := newSealedHarness(t)
	pub := filepath.Join(keygen(t, h, "T1"), "public.json")
	h.attrs["bidderId"] = "B004"
	code, out, se := h.run("--as", "bppa/bidder4", "bid", "seal", "--tender", "T1", "--price", "900000", "--pub", pub, "--doc-cid", h.docCID)
	if code != 0 {
		t.Fatalf("%d %s %s", code, out, se)
	}
	sec, err := sealed.LoadSecret(h.secrets, "T1", "B004")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "commitment="+sec.Commitment) || !strings.Contains(out, "cid="+sec.PackageCID) {
		t.Fatalf("output %q vs secret %v", out, sec)
	}
	if sec.Commitment != sealed.BidCommitment("T1", "B004", 900000, sec.Salt) {
		t.Error("commitment does not match the secret")
	}
	pkg, err := h.store.Cat(sec.PackageCID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(pkg), sec.Salt) || strings.Contains(string(pkg), "900000") || strings.Contains(out+se, sec.Salt) {
		t.Fatal("salt or price leaked into the package or the output")
	}
}

func TestBidSealRefusesToOverwriteSecretCLI(t *testing.T) {
	h := newSealedHarness(t)
	pub := filepath.Join(keygen(t, h, "T1"), "public.json")
	first := sealBid(t, h, "T1", "B004", 900000, pub)
	adds := h.store.adds
	code, _, se := h.run("--as", "bppa/bidder4", "bid", "seal", "--tender", "T1", "--price", "800000", "--pub", pub, "--doc-cid", h.docCID)
	if code != 1 || !strings.Contains(se, "secret already exists") {
		t.Fatalf("exit %d: %s", code, se)
	}
	if h.store.adds != adds {
		t.Error("a refused seal still added a package to IPFS")
	}
	again, _ := sealed.LoadSecret(h.secrets, "T1", "B004")
	if again != first {
		t.Fatal("secret changed despite refusal")
	}
	if code, _, se := h.run("--as", "bppa/bidder4", "bid", "seal", "--tender", "T1", "--price", "800000", "--pub", pub, "--doc-cid", h.docCID, "--force"); code != 0 {
		t.Fatalf("--force: %d %s", code, se)
	}
	if now, _ := sealed.LoadSecret(h.secrets, "T1", "B004"); now.Price != 800000 {
		t.Error("--force did not replace the secret")
	}
}

func TestBidSealRejectsWrongTenderKeyBadPriceIPFSDown(t *testing.T) {
	h := newSealedHarness(t)
	pub := filepath.Join(keygen(t, h, "T1"), "public.json")
	if code, _, se := h.run("--as", "bppa/b", "bid", "seal", "--tender", "T2", "--price", "5", "--pub", pub, "--doc-cid", h.docCID); code != 1 || !strings.Contains(se, "tender") {
		t.Fatalf("%d %s", code, se)
	}
	if code, _, _ := h.run("--as", "bppa/b", "bid", "seal", "--tender", "T1", "--price", "0", "--pub", pub, "--doc-cid", h.docCID); code != 2 {
		t.Error("zero price must be a usage error")
	}
	if code, _, _ := h.run("--as", "bppa/b", "bid", "seal", "--tender", "T1"); code != 2 {
		t.Error("missing --pub must be a usage error")
	}
	h.store.addErr = errors.New("ipfs down")
	if code, _, se := h.run("--as", "bppa/b", "bid", "seal", "--tender", "T1", "--price", "5", "--pub", pub, "--doc-cid", h.docCID); code != 1 || !strings.Contains(se, "ipfs down") {
		t.Fatalf("%d %s", code, se)
	}
	if ok, _ := sealed.SecretExists(h.secrets, "T1", "B001"); ok {
		t.Error("a secret was saved although IPFS failed")
	}
	h.store.addErr = nil
	delete(h.attrs, "bidderId")
	if code, _, _ := h.run("--as", "bppa/b", "bid", "seal", "--tender", "T1", "--price", "5", "--pub", pub, "--doc-cid", h.docCID); code != 1 {
		t.Error("missing bidderId attribute must fail")
	}
}

func TestBidSubmitSendsCommitmentAndCID(t *testing.T) {
	h := newSealedHarness(t)
	pub := filepath.Join(keygen(t, h, "T1"), "public.json")
	sec := sealBid(t, h, "T1", "B004", 900000, pub)
	h.ledger.results["SubmitBid"] = ""
	code, _, se := h.run("--as", "bppa/bidder4", "bid", "submit", "--tender", "T1")
	if code != 0 {
		t.Fatalf("%d %s", code, se)
	}
	c := h.ledger.calls[len(h.ledger.calls)-1]
	if !c.submit || c.fn != "SubmitBid" || strings.Join(c.args, ",") != "T1,"+sec.Commitment+","+sec.PackageCID {
		t.Fatalf("call %+v", c)
	}
	for _, a := range c.args {
		if a == sec.Salt {
			t.Fatal("salt sent to the chain at submit")
		}
	}
}

func TestBidSubmitNeedsSealedSecret(t *testing.T) {
	h := newSealedHarness(t)
	if code, _, se := h.run("--as", "bppa/bidder1", "bid", "submit", "--tender", "T1"); code != 1 || !strings.Contains(se, "no secret") {
		t.Fatalf("%d %s", code, se)
	}
	// A secret from commit-bid has no package CID.
	if code, _, se := h.run("--as", "bppa/bidder1", "commit-bid", "--tender", "T1", "--price", "5"); code != 0 {
		t.Fatalf("%d %s", code, se)
	}
	if code, _, se := h.run("--as", "bppa/bidder1", "bid", "submit", "--tender", "T1"); code != 1 || !strings.Contains(se, "bid seal") {
		t.Fatalf("%d %s", code, se)
	}
	if code, _, _ := h.run("--as", "bppa/bidder1", "bid", "submit"); code != 2 {
		t.Error("missing --tender must be a usage error")
	}
	if code, _, _ := h.run("--as", "bppa/bidder1", "bid"); code != 2 {
		t.Error("bid without subcommand must be a usage error")
	}
	if code, _, _ := h.run("--as", "bppa/bidder1", "bid", "nope"); code != 2 {
		t.Error("unknown bid subcommand must be a usage error")
	}
}

// openedFixture: tender T1 with a sealed B004 bid, shares for five holders, chain state wired into the fake ledger.
type openedFixture struct {
	h   *harness
	dir string
	pub string
	sec sealed.Secret
	tmp string
}

func newOpened(t *testing.T, status string) *openedFixture {
	h := newSealedHarness(t)
	dir := keygen(t, h, "T1")
	pub := filepath.Join(dir, "public.json")
	sec := sealBid(t, h, "T1", "B004", 900000, pub)
	setStatus(h, status)
	setBid(h, sec, "COMMITTED")
	return &openedFixture{h: h, dir: dir, pub: pub, sec: sec, tmp: t.TempDir()}
}

func setBid(h *harness, sec sealed.Secret, status string) {
	h.ledger.results["GetBid"] = fmt.Sprintf(`{"commitment":%q,"packageCID":%q,"status":%q}`, sec.Commitment, sec.PackageCID, status)
}

// partial runs `opening partial` as holder and writes the output file.
func (f *openedFixture) partial(t *testing.T, holder string) (string, int, string) {
	code, out, se := f.h.run("--as", holder, "opening", "partial", "--tender", "T1", "--bidder", "B004", "--share", shareFile(f.dir, holder))
	path := filepath.Join(f.tmp, strings.Replace(holder, "/", "-", 1)+".partial.json")
	if code == 0 {
		if err := os.WriteFile(path, []byte(out), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path, code, se
}

func (f *openedFixture) partials(t *testing.T, holders ...string) string {
	var paths []string
	for _, hd := range holders {
		p, code, se := f.partial(t, hd)
		if code != 0 {
			t.Fatalf("partial %s: %d %s", hd, code, se)
		}
		paths = append(paths, p)
	}
	return strings.Join(paths, ",")
}

func (f *openedFixture) reveal(extra ...string) (int, string, string) {
	args := append([]string{"--as", "lged/toc1", "opening", "reveal", "--tender", "T1", "--bidder", "B004", "--pub", f.pub, "--doc-cid", f.h.docCID}, extra...)
	return f.h.run(args...)
}

func submits(h *harness, fn string) []call {
	var out []call
	for _, c := range h.ledger.calls {
		if c.submit && c.fn == fn {
			out = append(out, c)
		}
	}
	return out
}

func TestOpeningPartialRefusedBeforeOpened(t *testing.T) {
	for _, st := range []string{"PUBLISHED", "CLOSED", "FAILED"} {
		f := newOpened(t, st)
		_, code, se := f.partial(t, "lged/toc1")
		want := fmt.Sprintf("ERROR: tender T1 is %s, opening needs OPENED", st)
		if code != 1 || !strings.Contains(se, want) {
			t.Fatalf("%s: exit %d stderr %q", st, code, se)
		}
	}
}

func TestOpeningRevealRefusedBeforeOpenedAndNothingSubmitted(t *testing.T) {
	f := newOpened(t, "OPENED")
	partials := f.partials(t, "lged/toc1", "bppa/toc-bppa", "cag/toc-cag")
	setStatus(f.h, "CLOSED") // the guard is checked at combine time too
	code, _, se := f.reveal("--partials", partials)
	if code != 1 || !strings.Contains(se, "tender T1 is CLOSED, opening needs OPENED") {
		t.Fatalf("%d %s", code, se)
	}
	if n := len(submits(f.h, "RevealBid")); n != 0 {
		t.Fatalf("RevealBid submitted %d times before OPENED", n)
	}
}

func TestOpeningPartialAllowedAfterOpenedStatuses(t *testing.T) {
	for _, st := range []string{"OPENED", "EVALUATED", "AWARDED"} {
		f := newOpened(t, st)
		if _, code, se := f.partial(t, "lged/toc1"); code != 0 {
			t.Fatalf("%s: %d %s", st, code, se)
		}
	}
}

func TestOpeningRevealThreeHoldersRevealsOnChain(t *testing.T) {
	f := newOpened(t, "OPENED")
	partials := f.partials(t, "lged/toc1", "bppa/toc-bppa", "cag/toc-cag")
	f.h.ledger.results["RevealBid"] = "REVEALED\n"
	code, out, se := f.reveal("--partials", partials)
	if code != 0 {
		t.Fatalf("%d %s %s", code, out, se)
	}
	if strings.TrimSpace(out) != "status=REVEALED price=900000" {
		t.Fatalf("output %q", out)
	}
	rs := submits(f.h, "RevealBid")
	if len(rs) != 1 || strings.Join(rs[0].args, ",") != "T1,B004,900000,"+f.sec.Salt {
		t.Fatalf("calls %+v", rs)
	}
	if f.h.user != "lged/toc1" {
		t.Errorf("revealed as %q", f.h.user)
	}
	if strings.Contains(out+se, f.sec.Salt) {
		t.Error("salt printed")
	}
}

func TestOpeningRevealThreeOverseers(t *testing.T) {
	f := newOpened(t, "OPENED")
	partials := f.partials(t, "acc/toc-acc", "bcc/toc-bcc", "cag/toc-cag")
	f.h.ledger.results["RevealBid"] = "REVEALED"
	if code, out, se := f.reveal("--partials", partials); code != 0 {
		t.Fatalf("%d %s %s", code, out, se)
	}
}

func TestOpeningRevealTwoPartialsFails(t *testing.T) {
	f := newOpened(t, "OPENED")
	partials := f.partials(t, "lged/toc1", "cag/toc-cag")
	code, _, se := f.reveal("--partials", partials)
	if code != 1 || !strings.Contains(se, "need 3") {
		t.Fatalf("%d %s", code, se)
	}
	if len(submits(f.h, "RevealBid")) != 0 {
		t.Fatal("revealed with two partials")
	}
}

func TestOpeningRevealDuplicatePartialFails(t *testing.T) {
	f := newOpened(t, "OPENED")
	p := f.partials(t, "lged/toc1", "cag/toc-cag")
	first := strings.Split(p, ",")[0]
	code, _, se := f.reveal("--partials", p+","+first)
	if code != 1 || !strings.Contains(se, "duplicate") {
		t.Fatalf("%d %s", code, se)
	}
}

func TestOpeningRevealWrongPartialDoesNotRevealGarbage(t *testing.T) {
	f := newOpened(t, "OPENED")
	p := strings.Split(f.partials(t, "lged/toc1", "bppa/toc-bppa", "cag/toc-cag"), ",")
	// replace the third partial by one for a different package (same holder, wrong point)
	sec2 := sealBidAs(t, f, "B003", 700000)
	_ = sec2
	other, code, se := f.partialFor(t, "cag/toc-cag", "B003")
	if code != 0 {
		t.Fatal(se)
	}
	p[2] = other
	code, _, se = f.reveal("--partials", strings.Join(p, ","))
	if code != 1 || !strings.Contains(se, "do not open the package") {
		t.Fatalf("%d %s", code, se)
	}
	if len(submits(f.h, "RevealBid")) != 0 {
		t.Fatal("garbage reveal submitted")
	}
}

func TestOpeningRevealSurplusPartialsExcludesWrongOne(t *testing.T) {
	f := newOpened(t, "OPENED")
	p := strings.Split(f.partials(t, "lged/toc1", "bppa/toc-bppa", "cag/toc-cag", "acc/toc-acc"), ",")
	sealBidAs(t, f, "B003", 700000)
	other, code, se := f.partialFor(t, "lged/toc1", "B003") // PE's partial is for another package
	if code != 0 {
		t.Fatal(se)
	}
	p[0] = other
	f.h.ledger.results["RevealBid"] = "REVEALED"
	code, out, se := f.reveal("--partials", strings.Join(p, ","))
	if code != 0 || !strings.Contains(out, "price=900000") || !strings.Contains(se, "excluded wrong partial(s) from: lged/toc1") {
		t.Fatalf("%d %q %q", code, out, se)
	}
}

// sealBidAs seals another bidder's bid under the fixture's key and points GetBid at the original B004 again.
func sealBidAs(t *testing.T, f *openedFixture, bidder string, price int) sealed.Secret {
	sec := sealBid(t, f.h, "T1", bidder, price, f.pub)
	f.h.attrs["bidderId"] = "B004"
	return sec
}

// partialFor makes holder's partial for a given bidder's package.
func (f *openedFixture) partialFor(t *testing.T, holder, bidder string) (string, int, string) {
	sec, _ := sealed.LoadSecret(f.h.secrets, "T1", bidder)
	saved := f.h.ledger.results["GetBid"]
	setBid(f.h, sec, "COMMITTED")
	code, out, se := f.h.run("--as", holder, "opening", "partial", "--tender", "T1", "--bidder", bidder, "--share", shareFile(f.dir, holder))
	f.h.ledger.results["GetBid"] = saved
	path := filepath.Join(f.tmp, bidder+"-"+strings.Replace(holder, "/", "-", 1)+".json")
	_ = os.WriteFile(path, []byte(out), 0o600)
	return path, code, se
}

func TestOpeningRevealRefusesCommitmentMismatch(t *testing.T) {
	f := newOpened(t, "OPENED")
	partials := f.partials(t, "lged/toc1", "bppa/toc-bppa", "cag/toc-cag")
	bad := f.sec
	bad.Commitment = strings.Repeat("0", 64) // the chain holds a different commitment than the package
	setBid(f.h, bad, "COMMITTED")
	code, _, se := f.reveal("--partials", partials)
	if code != 1 || !strings.Contains(se, "does not match its on-chain commitment") {
		t.Fatalf("%d %s", code, se)
	}
	if len(submits(f.h, "RevealBid")) != 0 {
		t.Fatal("revealed despite mismatch")
	}
}

func TestOpeningRevealDryRunAndAlreadyRevealed(t *testing.T) {
	f := newOpened(t, "OPENED")
	partials := f.partials(t, "lged/toc1", "bppa/toc-bppa", "cag/toc-cag")
	setBid(f.h, f.sec, "REVEALED")
	code, _, se := f.reveal("--partials", partials)
	if code != 1 || !strings.Contains(se, "REVEALED on chain") {
		t.Fatalf("%d %s", code, se)
	}
	code, out, se := f.reveal("--partials", partials, "--dry-run")
	if code != 0 || strings.TrimSpace(out) != "decrypted price=900000" {
		t.Fatalf("dry-run: %d %q %s", code, out, se)
	}
	if len(submits(f.h, "RevealBid")) != 0 {
		t.Fatal("dry-run submitted")
	}
}

func TestOpeningPartialRejectsWrongHolderTenderAndOpenFile(t *testing.T) {
	f := newOpened(t, "OPENED")
	// acting as another holder than the share's owner
	code, _, se := f.h.run("--as", "lged/toc2", "opening", "partial", "--tender", "T1", "--bidder", "B004", "--share", shareFile(f.dir, "lged/toc1"))
	if code != 1 || !strings.Contains(se, "belongs to holder") {
		t.Fatalf("%d %s", code, se)
	}
	code, _, se = f.h.run("--as", "lged/toc1", "opening", "partial", "--tender", "T9", "--bidder", "B004", "--share", shareFile(f.dir, "lged/toc1"))
	if code != 1 || !strings.Contains(se, "share of tender") {
		t.Fatalf("%d %s", code, se)
	}
	if err := os.Chmod(shareFile(f.dir, "lged/toc1"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, se = f.h.run("--as", "lged/toc1", "opening", "partial", "--tender", "T1", "--bidder", "B004", "--share", shareFile(f.dir, "lged/toc1"))
	if code != 1 || !strings.Contains(se, "permissions") {
		t.Fatalf("%d %s", code, se)
	}
	if code, _, _ := f.h.run("--as", "lged/toc1", "opening", "partial", "--tender", "T1"); code != 2 {
		t.Error("missing flags must be a usage error")
	}
}

func TestOpeningPartialPackageProblems(t *testing.T) {
	f := newOpened(t, "OPENED")
	share := shareFile(f.dir, "lged/toc1")
	run := func() (int, string) {
		code, _, se := f.h.run("--as", "lged/toc1", "opening", "partial", "--tender", "T1", "--bidder", "B004", "--share", share)
		return code, se
	}
	f.h.store.catErr = errors.New("ipfs down")
	if code, se := run(); code != 1 || !strings.Contains(se, "ipfs down") {
		t.Fatalf("%d %s", code, se)
	}
	f.h.store.catErr = nil
	f.h.ledger.results["GetBid"] = `{"commitment":"x","packageCID":"","status":"COMMITTED"}`
	if code, se := run(); code != 1 || !strings.Contains(se, "no package CID") {
		t.Fatalf("%d %s", code, se)
	}
	// package of another bidder behind the CID
	other := sealBidAs(t, f, "B003", 1)
	f.h.ledger.results["GetBid"] = fmt.Sprintf(`{"commitment":"x","packageCID":%q,"status":"COMMITTED"}`, other.PackageCID)
	if code, se := run(); code != 1 || !strings.Contains(se, "is for T1/B003") {
		t.Fatalf("%d %s", code, se)
	}
	// not a package
	cid, _ := f.h.store.Add([]byte("not json"))
	f.h.ledger.results["GetBid"] = fmt.Sprintf(`{"commitment":"x","packageCID":%q,"status":"COMMITTED"}`, cid)
	if code, se := run(); code != 1 || !strings.Contains(se, "not a bid package") {
		t.Fatalf("%d %s", code, se)
	}
	f.h.ledger.results["GetBid"] = `garbage`
	if code, se := run(); code != 1 || !strings.Contains(se, "GetBid") {
		t.Fatalf("%d %s", code, se)
	}
	f.h.ledger.results["GetTender"] = `garbage`
	if code, se := run(); code != 1 || !strings.Contains(se, "GetTender") {
		t.Fatalf("%d %s", code, se)
	}
}

func TestOpeningRevealBadInputs(t *testing.T) {
	f := newOpened(t, "OPENED")
	if code, _, _ := f.reveal(); code != 2 {
		t.Error("missing --partials must be a usage error")
	}
	if code, _, _ := f.reveal("--partials", filepath.Join(f.tmp, "missing.json")); code != 1 {
		t.Error("missing partial file must fail")
	}
	bad := filepath.Join(f.tmp, "bad.json")
	_ = os.WriteFile(bad, []byte("{}"), 0o600)
	if code, _, se := f.reveal("--partials", bad); code != 1 || !strings.Contains(se, "bad.json") {
		t.Fatalf("%d %s", code, se)
	}
}

func TestOfflineCommandsList(t *testing.T) {
	if !offline("opening", []string{"keygen"}) || !offline("tender", []string{"doc"}) {
		t.Error("keygen and tender doc must be offline")
	}
	if offline("opening", []string{"partial"}) || offline("bid", []string{"seal"}) || offline("opening", nil) {
		t.Error("ledger commands must need an identity")
	}
}

// newSealedHarness is newHarness with the secret store set through the environment.
func newSealedHarness(t *testing.T) *harness {
	h := newHarness(t)
	h.env["PCBD_SECRETS"] = h.secrets
	return h
}

func TestOpeningRevealPEPlusOneAllyRefused(t *testing.T) {
	f := newOpened(t, "OPENED")
	partials := f.partials(t, "lged/toc1", "bppa/toc-bppa")
	code, _, se := f.reveal("--partials", partials)
	if code != 1 || !strings.Contains(se, "need 3 distinct partials, got 2") {
		t.Fatalf("%d %s", code, se)
	}
	if len(submits(f.h, "RevealBid")) != 0 {
		t.Fatal("the procuring entity alone revealed a bid")
	}
}

func TestKeygenPrintsPublicKeyHashAndPerHolderFiles(t *testing.T) {
	h := newSealedHarness(t)
	out := keygen(t, h, "T1")
	for _, hd := range strings.Split(holderList, ",") {
		if _, err := os.Stat(shareFile(out, hd)); err != nil {
			t.Errorf("no share file for %s: %v", hd, err)
		}
	}
	out2 := filepath.Join(t.TempDir(), "o")
	code, so, _ := h.run("opening", "keygen", "--tender", "T1", "--holders", holderList, "--out", out2)
	if code != 0 {
		t.Fatalf("%d %s", code, so)
	}
	pj, err := os.ReadFile(filepath.Join(out2, "public.json"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(pj)
	if want := "public.json sha256=" + hex.EncodeToString(sum[:]); !strings.Contains(so, want) {
		t.Fatalf("keygen output lacks %q:\n%s", want, so)
	}
}

func TestKeygenLeavesNoPartialOutputOnRefusal(t *testing.T) {
	h := newSealedHarness(t)
	out := filepath.Join(t.TempDir(), "o")
	if err := sealed.WritePrivateFile(out, "cag-toc-cag.share.json", []byte("old"), false); err != nil {
		t.Fatal(err)
	}
	code, _, se := h.run("opening", "keygen", "--tender", "T1", "--holders", holderList, "--out", out)
	if code != 1 || !strings.Contains(se, "already exists") {
		t.Fatalf("%d %s", code, se)
	}
	ents, _ := os.ReadDir(out)
	if len(ents) != 1 {
		t.Fatalf("refused keygen wrote %d files", len(ents)-1)
	}
}

func TestTenderDocAttachmentsIsEmptyArrayNotNull(t *testing.T) {
	h := newSealedHarness(t)
	dir := keygen(t, h, "T1")
	_, out, _ := h.run("tender", "doc", "--tender", "T1", "--title", "x", "--method", "RFQ", "--opening-pub", filepath.Join(dir, "public.json"))
	var cid string
	for _, l := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(l, "cid="); ok {
			cid = v
		}
	}
	doc, _ := h.store.Cat(cid)
	if !strings.Contains(string(doc), `"attachments":[]`) {
		t.Fatalf("doc: %s", doc)
	}
}

func TestBidSealRefusesDocumentThatDoesNotMatchChainHash(t *testing.T) {
	h := newSealedHarness(t)
	dir := keygen(t, h, "T1")
	pub := filepath.Join(dir, "public.json")
	// the document in IPFS is not the one whose hash the chain holds
	forgedCID := h.docCID
	h.docHash = strings.Repeat("0", 64)
	setStatus(h, "PUBLISHED")
	code, _, se := h.run("--as", "bppa/bidder4", "bid", "seal", "--tender", "T1", "--price", "5", "--pub", pub, "--doc-cid", forgedCID)
	if code != 1 || !strings.Contains(se, "does not hash to the docHash") {
		t.Fatalf("%d %s", code, se)
	}
	if ok, _ := sealed.SecretExists(h.secrets, "T1", "B001"); ok {
		t.Error("secret saved for an unauthenticated key")
	}
}

func TestBidSealUsesKeyFromDocumentWithoutPub(t *testing.T) {
	h := newSealedHarness(t)
	keygen(t, h, "T1")
	h.attrs["bidderId"] = "B004"
	code, out, se := h.run("--as", "bppa/bidder4", "bid", "seal", "--tender", "T1", "--price", "5", "--doc-cid", h.docCID)
	if code != 0 {
		t.Fatalf("%d %s %s", code, out, se)
	}
	if code, _, _ := h.run("--as", "bppa/bidder4", "bid", "seal", "--tender", "T1", "--price", "5"); code != 2 {
		t.Error("missing --doc-cid must be a usage error")
	}
}

func TestOpeningRevealRefusesUnauthenticatedKey(t *testing.T) {
	f := newOpened(t, "OPENED")
	partials := f.partials(t, "lged/toc1", "bppa/toc-bppa", "cag/toc-cag")
	f.h.docHash = strings.Repeat("1", 64)
	setStatus(f.h, "OPENED")
	code, _, se := f.reveal("--partials", partials)
	if code != 1 || !strings.Contains(se, "does not hash to the docHash") {
		t.Fatalf("%d %s", code, se)
	}
	if len(submits(f.h, "RevealBid")) != 0 {
		t.Fatal("revealed with an unauthenticated key")
	}
}

func TestKeygenPrintedHashIsTheRegisteredHash(t *testing.T) {
	h := newSealedHarness(t)
	out := filepath.Join(t.TempDir(), "o")
	code, so, se := h.run("opening", "keygen", "--tender", "T1", "--holders", holderList, "--out", out)
	if code != 0 {
		t.Fatal(se)
	}
	printed := strings.TrimSpace(so[strings.Index(so, "sha256=")+len("sha256="):])
	raw, _ := os.ReadFile(filepath.Join(out, "public.json"))
	sum := sha256.Sum256(raw) // the exact file bytes
	if printed != hex.EncodeToString(sum[:]) {
		t.Fatalf("printed %s, sha256(file bytes) %x", printed, sum)
	}
	code, so, se = h.run("--as", "bppa/registrar1", "opening", "register", "--tender", "T1", "--pub", filepath.Join(out, "public.json"))
	if code != 0 || !strings.Contains(so, printed) {
		t.Fatalf("%d %s %s", code, so, se)
	}
	c := h.ledger.calls[len(h.ledger.calls)-1]
	if !c.submit || c.fn != "RegisterOpeningKey" || strings.Join(c.args, ",") != "T1,"+printed {
		t.Fatalf("call %+v", c)
	}
	if code, _, _ := h.run("--as", "bppa/registrar1", "opening", "register", "--tender", "T2", "--pub", filepath.Join(out, "public.json")); code != 1 {
		t.Error("registering a key under another tender must fail")
	}
	if code, _, _ := h.run("--as", "bppa/registrar1", "opening", "register", "--tender", "T1"); code != 2 {
		t.Error("missing --pub must be a usage error")
	}
}

func TestBidSealRefusesKeyThatIsNotTheRegisteredOne(t *testing.T) {
	// A malicious PE publishes a document with its own key: the doc hash matches the chain's docHash,
	// but BPPA registered a different key.
	h := newSealedHarness(t)
	keygen(t, h, "T1")
	h.ledger.results["GetOpeningKey"] = `{"sha256":"` + strings.Repeat("a", 64) + `"}`
	code, _, se := h.run("--as", "bppa/bidder4", "bid", "seal", "--tender", "T1", "--price", "5", "--doc-cid", h.docCID)
	if code != 1 || !strings.Contains(se, "not the key registered on chain") {
		t.Fatalf("%d %s", code, se)
	}
	if ok, _ := sealed.SecretExists(h.secrets, "T1", "B001"); ok {
		t.Error("secret saved for an unregistered key")
	}
	h.ledger.errs["GetOpeningKey"] = errors.New("no opening key registered for tender T1")
	if code, _, se := h.run("--as", "bppa/bidder4", "bid", "seal", "--tender", "T1", "--price", "5", "--doc-cid", h.docCID); code != 1 || !strings.Contains(se, "no registered opening key") {
		t.Fatalf("%d %s", code, se)
	}
}

func TestBidSealRefusesPubNotMatchingRegisteredHash(t *testing.T) {
	h := newSealedHarness(t)
	keygen(t, h, "T1")
	other := filepath.Join(keygen(t, newSealedHarness(t), "T1"), "public.json")
	code, _, se := h.run("--as", "bppa/bidder4", "bid", "seal", "--tender", "T1", "--price", "5", "--pub", other, "--doc-cid", h.docCID)
	if code != 1 || !strings.Contains(se, "differs from the opening key registered on chain") {
		t.Fatalf("%d %s", code, se)
	}
}

func TestOpeningRevealRefusesUnregisteredKey(t *testing.T) {
	f := newOpened(t, "OPENED")
	partials := f.partials(t, "lged/toc1", "bppa/toc-bppa", "cag/toc-cag")
	f.h.ledger.results["GetOpeningKey"] = `{"sha256":"` + strings.Repeat("b", 64) + `"}`
	code, _, se := f.reveal("--partials", partials)
	if code != 1 || !strings.Contains(se, "not the key registered on chain") {
		t.Fatalf("%d %s", code, se)
	}
	if len(submits(f.h, "RevealBid")) != 0 {
		t.Fatal("revealed with an unregistered key")
	}
}

func TestBidSealPassesOtherOpeningKeyErrorsThrough(t *testing.T) {
	h := newSealedHarness(t)
	keygen(t, h, "T1")
	h.ledger.errs["GetOpeningKey"] = errors.New("peer unreachable")
	code, _, se := h.run("--as", "bppa/bidder4", "bid", "seal", "--tender", "T1", "--price", "5", "--doc-cid", h.docCID)
	if code != 1 || !strings.Contains(se, "peer unreachable") || strings.Contains(se, "no registered opening key") {
		t.Fatalf("%d %s", code, se)
	}
}
