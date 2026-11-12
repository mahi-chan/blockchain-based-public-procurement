package procure

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"pcbd/internal/opening"
	"pcbd/internal/sealed"
)

type mapLedger struct{ data map[string]string }

func (m *mapLedger) Evaluate(fn string, args ...string) ([]byte, error) {
	k := strings.Join(append([]string{fn}, args...), "|")
	if v, ok := m.data[k]; ok {
		return []byte(v), nil
	}
	return nil, errors.New("not found: " + k)
}

type mapStore struct{ objs map[string][]byte }

func (s *mapStore) Add(b []byte) (string, error) {
	sum := sha256.Sum256(b)
	cid := "bafy" + hex.EncodeToString(sum[:])[:20]
	s.objs[cid] = b
	return cid, nil
}

func (s *mapStore) Cat(cid string) ([]byte, error) {
	if b, ok := s.objs[cid]; ok {
		return b, nil
	}
	return nil, errors.New("not found: " + cid)
}

type fixture struct {
	l   *mapLedger
	s   *mapStore
	pub opening.PublicKey
	cid string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pub, _, err := opening.Generate("T1", strings.Split(DefaultHolders, ","), 3)
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := json.Marshal(TenderDocument{Title: "Road", Method: "RFQ", OpeningKey: pub})
	f := &fixture{l: &mapLedger{data: map[string]string{}}, s: &mapStore{objs: map[string][]byte{}}, pub: pub}
	f.cid, _ = f.s.Add(doc)
	sum := sha256.Sum256(doc)
	kh, _ := opening.KeyHash(pub)
	f.l.data["GetTender|T1"] = `{"docHash":"` + hex.EncodeToString(sum[:]) + `","status":"PUBLISHED"}`
	f.l.data["GetOpeningKey|T1"] = `{"sha256":"` + kh + `"}`
	return f
}

func TestTrustedKeyAcceptsRegisteredKey(t *testing.T) {
	f := newFixture(t)
	got, err := TrustedKey(f.l, f.s, "T1", f.cid, &f.pub)
	if err != nil || got.Pub != f.pub.Pub {
		t.Fatal(got, err)
	}
	if _, err := TrustedKey(f.l, f.s, "T1", f.cid, nil); err != nil {
		t.Fatal(err)
	}
}

func TestTrustedKeyRefusesDocumentThatDoesNotMatchChainHash(t *testing.T) {
	f := newFixture(t)
	f.l.data["GetTender|T1"] = `{"docHash":"` + strings.Repeat("0", 64) + `"}`
	if _, err := TrustedKey(f.l, f.s, "T1", f.cid, nil); err == nil || !strings.Contains(err.Error(), "does not hash to the docHash") {
		t.Fatal(err)
	}
}

func TestTrustedKeyRefusesKeyThatIsNotTheRegisteredOne(t *testing.T) {
	f := newFixture(t)
	f.l.data["GetOpeningKey|T1"] = `{"sha256":"` + strings.Repeat("a", 64) + `"}`
	if _, err := TrustedKey(f.l, f.s, "T1", f.cid, nil); err == nil || !strings.Contains(err.Error(), "is not the key registered on chain by BPPA") {
		t.Fatal(err)
	}
	f = newFixture(t)
	other, _, _ := opening.Generate("T1", strings.Split(DefaultHolders, ","), 3)
	if _, err := TrustedKey(f.l, f.s, "T1", f.cid, &other); err == nil || !strings.Contains(err.Error(), "differs from the opening key registered on chain") {
		t.Fatal(err)
	}
}

func TestTrustedKeyUnregisteredAndOtherErrors(t *testing.T) {
	f := newFixture(t)
	delete(f.l.data, "GetOpeningKey|T1")
	if _, err := TrustedKey(f.l, f.s, "T1", f.cid, nil); err == nil || strings.Contains(err.Error(), "no registered opening key") {
		t.Fatalf("other errors must pass through: %v", err)
	}
	el := errLedger{f.l, errors.New("chaincode response 500, no opening key registered for tender T1")}
	if _, err := TrustedKey(el, f.s, "T1", f.cid, nil); err == nil || !strings.Contains(err.Error(), "no registered opening key") {
		t.Fatal(err)
	}
	f.l.data["GetTender|T1"] = `{}`
	if _, err := TrustedKey(f.l, f.s, "T1", f.cid, nil); err == nil || !strings.Contains(err.Error(), "no docHash") {
		t.Fatal(err)
	}
	if _, err := TrustedKey(f.l, f.s, "T9", f.cid, nil); err == nil {
		t.Fatal("unknown tender")
	}
}

// errLedger fails GetOpeningKey with err and defers everything else.
type errLedger struct {
	Evaluator
	err error
}

func (e errLedger) Evaluate(fn string, args ...string) ([]byte, error) {
	if fn == "GetOpeningKey" {
		return nil, e.err
	}
	return e.Evaluator.Evaluate(fn, args...)
}

func TestRequireOpened(t *testing.T) {
	f := newFixture(t)
	if err := RequireOpened(f.l, "T1"); err == nil || !strings.Contains(err.Error(), "opening needs OPENED") {
		t.Fatal(err)
	}
	for st, want := range map[string]bool{"OPENED": true, "AWARDED": true, "FAILED": false, "CLOSED": false, "PUBLISHED": false} {
		if OpenedStatus(st) != want {
			t.Errorf("OpenedStatus(%s)", st)
		}
	}
	f.l.data["GetTender|T1"] = `{"status":"OPENED"}`
	if err := RequireOpened(f.l, "T1"); err != nil {
		t.Fatal(err)
	}
	f.l.data["GetTender|T1"] = `nope`
	if RequireOpened(f.l, "T1") == nil || RequireOpened(f.l, "T9") == nil {
		t.Fatal("bad responses accepted")
	}
}

func TestFetchPackageProblems(t *testing.T) {
	f := newFixture(t)
	salt, _ := sealed.NewSalt()
	pkg, err := sealed.Encrypt(f.pub, sealed.Plain{TenderID: "T1", BidderID: "B001", Price: 5, Salt: salt})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := pkg.Marshal()
	cid, _ := f.s.Add(raw)
	f.l.data["GetBid|T1|B001"] = `{"commitment":"c","packageCID":"` + cid + `","status":"COMMITTED"}`
	b, got, err := FetchPackage(f.l, f.s, "T1", "B001")
	if err != nil || b.Commitment != "c" || got.BidderID != "B001" {
		t.Fatal(b, err)
	}
	f.l.data["GetBid|T1|B002"] = `{"commitment":"c","status":"COMMITTED"}`
	if _, _, err := FetchPackage(f.l, f.s, "T1", "B002"); err == nil || !strings.Contains(err.Error(), "has no package CID on chain") {
		t.Fatal(err)
	}
	f.l.data["GetBid|T1|B003"] = `{"packageCID":"` + cid + `"}` // B001's package presented as B003's
	if _, _, err := FetchPackage(f.l, f.s, "T1", "B003"); err == nil || !strings.Contains(err.Error(), "is for T1/B001, not T1/B003") {
		t.Fatal(err)
	}
	f.l.data["GetBid|T1|B004"] = `{"packageCID":"missing"}`
	if _, _, err := FetchPackage(f.l, f.s, "T1", "B004"); err == nil {
		t.Fatal("missing object")
	}
	f.s.objs["junk"] = []byte("{")
	f.l.data["GetBid|T1|B005"] = `{"packageCID":"junk"}`
	if _, _, err := FetchPackage(f.l, f.s, "T1", "B005"); err == nil {
		t.Fatal("junk package")
	}
	f.l.data["GetBid|T1|B006"] = `x`
	if _, _, err := FetchPackage(f.l, f.s, "T1", "B006"); err == nil {
		t.Fatal("bad bid json")
	}
	if _, _, err := FetchPackage(f.l, f.s, "T1", "B999"); err == nil {
		t.Fatal("missing bid")
	}
}
