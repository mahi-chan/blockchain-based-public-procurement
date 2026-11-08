package opening

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"filippo.io/edwards25519"
)

var holders = []string{"lged/toc1", "lged/toc2", "lged/toc3", "bppa/toc-bppa", "cag/toc-cag"}

// kpoint returns r*G and r*P for a fresh r, the K and S of one bid package.
func kpoint(t *testing.T, pub PublicKey) (k, s []byte) {
	t.Helper()
	r, err := randomScalar()
	if err != nil {
		t.Fatal(err)
	}
	p, err := parsePoint(pub.Pub)
	if err != nil {
		t.Fatal(err)
	}
	kk := new(edwards25519.Point).ScalarBaseMult(r)
	ss := new(edwards25519.Point).ScalarMult(r, p)
	return kk.Bytes(), ss.Bytes()
}

func setup(t *testing.T) (PublicKey, []Share, []byte, []byte) {
	t.Helper()
	pub, shares, err := Generate("T-1", holders, 4)
	if err != nil {
		t.Fatal(err)
	}
	k, s := kpoint(t, pub)
	return pub, shares, k, s
}

func partials(t *testing.T, shares []Share, k []byte, idx ...int) []Partial {
	t.Helper()
	var out []Partial
	for _, i := range idx {
		p, err := PartialDecrypt(shares[i], k)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func TestAnyThreeOfFiveRecoverS(t *testing.T) {
	pub, shares, k, want := setup(t)
	n := 0
	for skip := 0; skip < 5; skip++ { // every 4-subset = all but one holder
		var idx []int
		for i := 0; i < 5; i++ {
			if i != skip {
				idx = append(idx, i)
			}
		}
		got, err := Combine(pub, k, partials(t, shares, k, idx...))
		if err != nil {
			t.Fatalf("subset %v: %v", idx, err)
		}
		if hex.EncodeToString(got) != hex.EncodeToString(want) {
			t.Fatalf("subset %v recovered a different S", idx)
		}
		n++
	}
	if n != 5 {
		t.Fatalf("tested %d subsets", n)
	}
}

func TestCombineOrderAndSurplusDoNotMatter(t *testing.T) {
	pub, shares, k, want := setup(t)
	got, err := Combine(pub, k, partials(t, shares, k, 4, 0, 3, 1, 2))
	if err != nil || hex.EncodeToString(got) != hex.EncodeToString(want) {
		t.Fatalf("5 partials in odd order: %v", err)
	}
}

func TestCombineNeedsThreshold(t *testing.T) {
	pub, shares, k, _ := setup(t)
	// three partials are refused, including the three LGED (procuring entity) holders
	for _, idx := range [][]int{{0, 1}, {0, 1, 2}, {0, 3, 4}} {
		_, err := Combine(pub, k, partials(t, shares, k, idx...))
		if err == nil || !strings.Contains(err.Error(), "need 4") {
			t.Fatalf("%v: want error with 'need 4', got %v", idx, err)
		}
	}
	if _, err := Combine(pub, k, nil); err == nil {
		t.Fatal("no partials must fail")
	}
}

func TestCombineRejectsDuplicateIndex(t *testing.T) {
	pub, shares, k, _ := setup(t)
	ps := partials(t, shares, k, 1, 1, 2, 3) // index 1 twice: only two distinct shares
	_, err := Combine(pub, k, ps)
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("want duplicate error, got %v", err)
	}
}

func TestCombineRejectsDuplicateHolder(t *testing.T) {
	pub, shares, k, _ := setup(t)
	ps := partials(t, shares, k, 0, 1, 2, 3)
	ps[2].Holder = ps[0].Holder // same holder presenting a second index
	_, err := Combine(pub, k, ps)
	if err == nil || !strings.Contains(err.Error(), "duplicate holder") {
		t.Fatalf("want duplicate holder error, got %v", err)
	}
}

func TestCombineRejectsHolderIndexMismatch(t *testing.T) {
	pub, shares, k, _ := setup(t)
	ps := partials(t, shares, k, 0, 1, 2, 3)
	ps[0].Holder = "mallory/x"
	if _, err := Combine(pub, k, ps); err == nil || !strings.Contains(err.Error(), "holder") {
		t.Fatalf("want holder error, got %v", err)
	}
}

func TestCombineRejectsTenderMismatchAndBadIndex(t *testing.T) {
	pub, shares, k, _ := setup(t)
	ps := partials(t, shares, k, 0, 1, 2, 3)
	ps[1].TenderID = "OTHER"
	if _, err := Combine(pub, k, ps); err == nil || !strings.Contains(err.Error(), "tender") {
		t.Fatalf("want tender mismatch, got %v", err)
	}
	ps = partials(t, shares, k, 0, 1, 2, 3)
	ps[2].Index = 7
	if _, err := Combine(pub, k, ps); err == nil || !strings.Contains(err.Error(), "index") {
		t.Fatalf("want index error, got %v", err)
	}
}

func TestWrongPartialGivesDifferentS(t *testing.T) {
	// Without a correctness proof a bad partial is not detected by Combine; it must
	// at least not yield the true S (the GCM tag then rejects the package).
	pub, shares, k, want := setup(t)
	ps := partials(t, shares, k, 0, 1, 2, 3)
	other, _ := kpoint(t, pub)
	bad, err := PartialDecrypt(shares[2], other)
	if err != nil {
		t.Fatal(err)
	}
	ps[2].D = bad.D
	got, err := Combine(pub, k, ps)
	if err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(got) == hex.EncodeToString(want) {
		t.Fatal("a wrong partial produced the true S")
	}
}

func TestLoweredThresholdInPublicKeyIsRefused(t *testing.T) {
	// An attacker lowering the threshold in a copy of the public key to 3 must not
	// get S from three partials (and the LGED-only composition is refused outright).
	pub, shares, k, _ := setup(t)
	forged := pub
	forged.Threshold = 3
	for _, idx := range [][]int{{0, 1, 2}, {0, 3, 4}} {
		if _, err := Combine(forged, k, partials(t, shares, k, idx...)); err == nil {
			t.Fatalf("forged threshold 3 accepted with %v", idx)
		}
	}
}

func TestGenerateRejectsBadThreshold(t *testing.T) {
	for _, th := range []int{1, 0, -1, 6} {
		if _, _, err := Generate("T-1", holders, th); err == nil {
			t.Errorf("threshold %d with 5 holders must fail", th)
		}
	}
}

func TestGenerateRejectsBadInput(t *testing.T) {
	if _, _, err := Generate("", holders, 4); err == nil {
		t.Error("empty tender ID must fail")
	}
	if _, _, err := Generate("T-1", []string{"bppa/a", "cag/b", "bppa/a"}, 2); err == nil {
		t.Error("duplicate holders must fail")
	}
	if _, _, err := Generate("T-1", []string{"bppa/a", "", "acc/c"}, 2); err == nil {
		t.Error("empty holder must fail")
	}
}

func TestGenerateShape(t *testing.T) {
	pub, shares, err := Generate("T-1", holders, 4)
	if err != nil {
		t.Fatal(err)
	}
	if pub.TenderID != "T-1" || pub.Threshold != 4 || pub.N != 5 || len(shares) != 5 || len(pub.Holders) != 5 {
		t.Fatalf("bad shape: %+v", pub)
	}
	seen := map[string]bool{}
	for i, s := range shares {
		if s.Index != i || s.Holder != holders[i] || s.TenderID != "T-1" || len(s.Scalar) != 64 {
			t.Errorf("share %d: %+v", i, s)
		}
		seen[s.Scalar] = true
	}
	if len(seen) != 5 {
		t.Error("shares must be distinct")
	}
	if _, err := parsePoint(pub.Pub); err != nil {
		t.Errorf("public key invalid: %v", err)
	}
}

func TestShareStringHidesScalar(t *testing.T) {
	_, shares, _ := Generate("T-1", holders, 4)
	if strings.Contains(shares[0].String(), shares[0].Scalar) {
		t.Fatal("Share.String leaks the scalar")
	}
}

func TestPartialDecryptRejectsBadPoints(t *testing.T) {
	_, shares, _, _ := setup(t)
	identity := edwards25519.NewIdentityPoint().Bytes()
	// (0, -1): a point of order 2, valid on the curve but not in the prime-order group.
	order2, _ := hex.DecodeString("ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f")
	// y = p+1 decodes to the identity but is not the canonical encoding.
	noncanon, _ := hex.DecodeString("eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f")
	// the first y that is not the y-coordinate of any curve point
	var offCurve []byte
	for y := byte(2); offCurve == nil; y++ {
		b := make([]byte, 32)
		b[0] = y
		if _, err := new(edwards25519.Point).SetBytes(b); err != nil {
			offCurve = b
		}
	}
	for name, k := range map[string][]byte{
		"identity": identity, "small order": order2, "short": {1, 2, 3}, "off curve": offCurve, "non-canonical": noncanon,
	} {
		if _, err := PartialDecrypt(shares[0], k); err == nil {
			t.Errorf("%s: PartialDecrypt accepted the point", name)
		}
	}
}

func TestPartialDecryptRejectsBadShare(t *testing.T) {
	pub, shares, k, _ := setup(t)
	_ = pub
	bad := shares[0]
	bad.Scalar = "zz"
	if _, err := PartialDecrypt(bad, k); err == nil {
		t.Error("non-hex scalar accepted")
	}
	bad.Scalar = strings.Repeat("ff", 32) // not canonical (>= group order)
	if _, err := PartialDecrypt(bad, k); err == nil {
		t.Error("non-canonical scalar accepted")
	}
}

func TestParsePointRejectsBadHex(t *testing.T) {
	if _, err := parsePoint("nothex"); err == nil {
		t.Error("bad hex accepted")
	}
}

func TestCombineRejectsBadPublicKey(t *testing.T) {
	pub, shares, k, _ := setup(t)
	bad := pub
	bad.Threshold = 9
	if _, err := Combine(bad, k, partials(t, shares, k, 0, 1, 2, 3)); err == nil {
		t.Error("threshold > N accepted")
	}
	bad = pub
	bad.Holders = bad.Holders[:2]
	if _, err := Combine(bad, k, partials(t, shares, k, 0, 1, 2, 3)); err == nil {
		t.Error("holder list of wrong length accepted")
	}
	if _, err := Combine(pub, []byte{1}, partials(t, shares, k, 0, 1, 2, 3)); err == nil {
		t.Error("bad K accepted")
	}
	ps := partials(t, shares, k, 0, 1, 2, 3)
	ps[1].D = "zz"
	if _, err := Combine(pub, k, ps); err == nil {
		t.Error("bad D accepted")
	}
}

func TestGenerateRejectsOrganisationWithThresholdShares(t *testing.T) {
	// three LGED holders with t=3: the procuring entity alone could open every bid
	if _, _, err := Generate("T-1", holders, 3); err == nil || !strings.Contains(err.Error(), `"lged"`) {
		t.Fatalf("want lged composition error, got %v", err)
	}
	if _, _, err := Generate("T-1", holders, 2); err == nil {
		t.Error("t=2 with 3 LGED holders accepted")
	}
	if _, _, err := Generate("T-1", holders, 4); err != nil {
		t.Errorf("4-of-5 must be accepted: %v", err)
	}
	// a hand-edited public key with a weak composition is refused by the parser
	pub, _, _ := Generate("T-1", holders, 4)
	pub.Threshold = 3
	b, _ := json.Marshal(pub)
	if _, err := ParsePublicKey(b); err == nil {
		t.Error("ParsePublicKey accepted a key where one org holds t shares")
	}
}

func TestGenerateRejectsTooManyHolders(t *testing.T) {
	var hs []string
	for i := 0; i <= MaxHolders; i++ {
		hs = append(hs, fmt.Sprintf("o%d/u", i))
	}
	if _, _, err := Generate("T", hs, 3); err == nil {
		t.Error("too many holders accepted")
	}
}

func TestParseShareBoundsIndex(t *testing.T) {
	_, shares, _ := Generate("T-1", holders, 4)
	s := shares[0]
	s.Index = MaxHolders
	b, _ := json.Marshal(s)
	if _, err := ParseShare(b); err == nil {
		t.Error("out-of-range index accepted")
	}
}

func TestHolderValidation(t *testing.T) {
	for _, bad := range []string{"LGED/toc1", "lged /toc1", "lged/ toc1", "toc1", "nowhere/toc1", "lged/", "/toc1", "lged/toc1 ", "lged/TOC1", "lged/toc1/x", "lged\\toc1", "lged/../x"} {
		if err := ValidateHolder(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
		hs := []string{bad, "bppa/toc-bppa", "cag/toc-cag"}
		if _, _, err := Generate("T", hs, 2); err == nil {
			t.Errorf("Generate accepted holder %q", bad)
		}
	}
	for _, good := range holders {
		if err := ValidateHolder(good); err != nil {
			t.Errorf("%q refused: %v", good, err)
		}
	}
}

func TestParsePublicKeyAndCombineValidateHolders(t *testing.T) {
	pub, shares, k, _ := setup(t)
	bad := pub
	bad.Holders = append([]string(nil), pub.Holders...)
	bad.Holders[0] = "LGED/toc1"
	b, _ := json.Marshal(bad)
	if _, err := ParsePublicKey(b); err == nil {
		t.Error("ParsePublicKey accepted an aliased holder")
	}
	ps := partials(t, shares, k, 0, 1, 2, 3)
	ps[0].Holder = "lged /toc1"
	if _, err := Combine(pub, k, ps); err == nil || !strings.Contains(err.Error(), "must look like") {
		t.Errorf("Combine accepted an aliased holder: %v", err)
	}
}

func TestKeyHashIsStableAndMatchesCanonicalBytes(t *testing.T) {
	pub, _, _ := Generate("T-1", holders, 4)
	h1, err := KeyHash(pub)
	if err != nil || len(h1) != 64 {
		t.Fatal(h1, err)
	}
	// survives a compact-JSON round trip (as embedded in the tender document)
	compact, _ := json.Marshal(pub)
	back, err := ParsePublicKey(compact)
	if err != nil {
		t.Fatal(err)
	}
	h2, _ := KeyHash(back)
	cb, _ := CanonicalBytes(pub)
	sum := sha256.Sum256(cb)
	if h1 != h2 || h1 != hex.EncodeToString(sum[:]) {
		t.Fatalf("hash not canonical: %s %s", h1, h2)
	}
	pub.Pub = pub.Pub[:62] + "00"
	if h3, _ := KeyHash(pub); h3 == h1 {
		t.Fatal("different key, same hash")
	}
}
