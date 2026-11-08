package sealed

import (
	"encoding/hex"
	"strings"
	"testing"

	"pcbd/internal/opening"
)

var testHolders = []string{"lged/toc1", "lged/toc2", "lged/toc3", "bppa/toc-bppa", "cag/toc-cag"}

func testKey(t *testing.T) (opening.PublicKey, []opening.Share) {
	t.Helper()
	pub, shares, err := opening.Generate("LGED-2026-0001", testHolders, 4)
	if err != nil {
		t.Fatal(err)
	}
	return pub, shares
}

func plain() Plain {
	return Plain{TenderID: "LGED-2026-0001", BidderID: "B004", Price: 900000, Salt: testSalt}
}

func openWith(t *testing.T, pub opening.PublicKey, shares []opening.Share, pkg Package, idx ...int) (Plain, error) {
	t.Helper()
	k, err := hex.DecodeString(pkg.K)
	if err != nil {
		t.Fatal(err)
	}
	var parts []opening.Partial
	for _, i := range idx {
		p, err := opening.PartialDecrypt(shares[i], k)
		if err != nil {
			t.Fatal(err)
		}
		parts = append(parts, p)
	}
	s, err := opening.Combine(pub, k, parts)
	if err != nil {
		return Plain{}, err
	}
	return DecryptWithS(pkg, s)
}

func TestEncryptThenThresholdDecrypt(t *testing.T) {
	pub, shares := testKey(t)
	pkg, err := Encrypt(pub, plain())
	if err != nil {
		t.Fatal(err)
	}
	if pkg.V != 1 || pkg.TenderID != "LGED-2026-0001" || pkg.BidderID != "B004" {
		t.Fatalf("bad header: %+v", pkg)
	}
	for _, subset := range [][]int{{0, 1, 2, 3}, {0, 3, 4, 1}, {4, 2, 1, 3}} {
		got, err := openWith(t, pub, shares, pkg, subset...)
		if err != nil {
			t.Fatalf("subset %v: %v", subset, err)
		}
		if got != plain() {
			t.Fatalf("subset %v: got %+v", subset, got)
		}
	}
}

func TestPackageDoesNotContainPlaintext(t *testing.T) {
	pub, _ := testKey(t)
	pkg, _ := Encrypt(pub, plain())
	b, err := pkg.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), testSalt) || strings.Contains(string(b), "900000") {
		t.Fatalf("package leaks plaintext: %s", b)
	}
}

func TestEncryptIsRandomised(t *testing.T) {
	pub, _ := testKey(t)
	a, _ := Encrypt(pub, plain())
	b, _ := Encrypt(pub, plain())
	if a.K == b.K || a.Nonce == b.Nonce || a.CT == b.CT {
		t.Fatal("two packages of the same bid share K, nonce or ciphertext")
	}
}

func TestOpeningNeedsThreeHolders(t *testing.T) {
	pub, shares := testKey(t)
	pkg, _ := Encrypt(pub, plain())
	if _, err := openWith(t, pub, shares, pkg, 0, 1); err == nil || !strings.Contains(err.Error(), "need 4") {
		t.Fatalf("two partials: %v", err)
	}
	// A key-less guess: S from a different package does not open this one.
	other, _ := Encrypt(pub, plain())
	k, _ := hex.DecodeString(other.K)
	var parts []opening.Partial
	for _, i := range []int{0, 1, 2, 3} {
		p, _ := opening.PartialDecrypt(shares[i], k)
		parts = append(parts, p)
	}
	s, _ := opening.Combine(pub, k, parts)
	if _, err := DecryptWithS(pkg, s); err == nil || !strings.Contains(err.Error(), "package authentication failed") {
		t.Fatalf("S of another package opened this one: %v", err)
	}
}

func flipHex(t *testing.T, h string) string {
	t.Helper()
	b, err := hex.DecodeString(h)
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)/2] ^= 1
	return hex.EncodeToString(b)
}

func TestTamperedCiphertextFails(t *testing.T) {
	pub, shares := testKey(t)
	pkg, _ := Encrypt(pub, plain())
	pkg.CT = flipHex(t, pkg.CT)
	if _, err := openWith(t, pub, shares, pkg, 0, 1, 2, 3); err == nil || !strings.Contains(err.Error(), "package authentication failed") {
		t.Fatalf("want authentication failure, got %v", err)
	}
}

func TestTamperedNonceFails(t *testing.T) {
	pub, shares := testKey(t)
	pkg, _ := Encrypt(pub, plain())
	pkg.Nonce = flipHex(t, pkg.Nonce)
	if _, err := openWith(t, pub, shares, pkg, 0, 1, 2, 3); err == nil || !strings.Contains(err.Error(), "package authentication failed") {
		t.Fatalf("want authentication failure, got %v", err)
	}
}

func TestWrongBidderAADFails(t *testing.T) {
	pub, shares := testKey(t)
	pkg, _ := Encrypt(pub, plain())
	pkg.BidderID = "B003" // a bid copied under another bidder's name
	if _, err := openWith(t, pub, shares, pkg, 0, 1, 2, 3); err == nil || !strings.Contains(err.Error(), "package authentication failed") {
		t.Fatalf("want authentication failure, got %v", err)
	}
}

func TestWrongTenderIDFails(t *testing.T) {
	pub, shares := testKey(t)
	pkg, _ := Encrypt(pub, plain())
	pkg.TenderID = "LGED-2026-0002" // package replayed into another tender
	if _, err := openWith(t, pub, shares, pkg, 0, 1, 2, 3); err == nil || !strings.Contains(err.Error(), "package authentication failed") {
		t.Fatalf("want authentication failure, got %v", err)
	}
}

func TestSwappedKFails(t *testing.T) {
	pub, shares := testKey(t)
	a, _ := Encrypt(pub, plain())
	b, _ := Encrypt(pub, plain())
	a.K = b.K
	if _, err := openWith(t, pub, shares, a, 0, 1, 2, 3); err == nil || !strings.Contains(err.Error(), "package authentication failed") {
		t.Fatalf("want authentication failure, got %v", err)
	}
}

func TestEncryptRejectsBadInput(t *testing.T) {
	pub, _ := testKey(t)
	cases := map[string]func(*Plain){
		"other tender":   func(p *Plain) { p.TenderID = "OTHER" },
		"pipe in bidder": func(p *Plain) { p.BidderID = "B|1" },
		"empty bidder":   func(p *Plain) { p.BidderID = "" },
		"zero price":     func(p *Plain) { p.Price = 0 },
		"short testSalt": func(p *Plain) { p.Salt = "abcd" },
	}
	for name, mut := range cases {
		p := plain()
		mut(&p)
		if _, err := Encrypt(pub, p); err == nil {
			t.Errorf("%s: Encrypt accepted the input", name)
		}
	}
	bad := pub
	bad.Pub = "00"
	if _, err := Encrypt(bad, plain()); err == nil {
		t.Error("bad public key accepted")
	}
}

func TestDecryptRejectsMalformedPackage(t *testing.T) {
	pub, _ := testKey(t)
	good, _ := Encrypt(pub, plain())
	s := make([]byte, 32)
	for name, mut := range map[string]func(*Package){
		"version":      func(p *Package) { p.V = 2 },
		"nonce hex":    func(p *Package) { p.Nonce = "zz" },
		"nonce len":    func(p *Package) { p.Nonce = "aabb" },
		"ct hex":       func(p *Package) { p.CT = "zz" },
		"ct too short": func(p *Package) { p.CT = "aabb" },
		"pipe tender":  func(p *Package) { p.TenderID = "A|B" },
	} {
		p := good
		mut(&p)
		if _, err := DecryptWithS(p, s); err == nil {
			t.Errorf("%s: DecryptWithS accepted the package", name)
		}
	}
	if _, err := DecryptWithS(good, []byte{1, 2}); err == nil {
		t.Error("short S accepted")
	}
}

func TestPackageMarshalRoundTrip(t *testing.T) {
	pub, shares := testKey(t)
	pkg, _ := Encrypt(pub, plain())
	b, err := pkg.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParsePackage(b)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := openWith(t, pub, shares, back, 1, 2, 3, 4); err != nil || got != plain() {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	if _, err := ParsePackage([]byte("{")); err == nil {
		t.Error("bad JSON accepted")
	}
	if _, err := ParsePackage([]byte(`{"V":1,"extra":1}`)); err == nil {
		t.Error("unknown field accepted")
	}
}

func TestKeyDerivationDomainSeparated(t *testing.T) {
	// Independent vector: printf 'PCBD-PKG-v1' + 32 zero bytes | sha256sum
	got := hex.EncodeToString(deriveKey(make([]byte, 32)))
	if got != "9211d0f32f5af4299ed24ac0be9b1d3343a83f0a4771925c35fee06afc67de12" {
		t.Fatal(got)
	}
}

func TestCiphertextLengthHidesPriceLength(t *testing.T) {
	pub, shares := testKey(t)
	short, long := plain(), plain()
	short.Price, long.Price = 5, 999999999999
	a, err := Encrypt(pub, short)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Encrypt(pub, long)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.CT) != len(b.CT) {
		t.Fatalf("ciphertext length leaks the price length: %d vs %d", len(a.CT), len(b.CT))
	}
	got, err := openWith(t, pub, shares, b, 0, 1, 2, 3)
	if err != nil || got != long {
		t.Fatalf("padded package does not open: %+v %v", got, err)
	}
}
