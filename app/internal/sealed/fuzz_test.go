package sealed

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"pcbd/internal/opening"
)

func fuzzKey(f *testing.F) (opening.PublicKey, []opening.Share) {
	f.Helper()
	pub, shares, err := opening.Generate("LGED-2026-0001", testHolders, 4)
	if err != nil {
		f.Fatal(err)
	}
	return pub, shares
}

// FuzzParsePackage: untrusted package bytes from IPFS. No panic; an accepted package re-marshals to a
// package that parses to the same value.
func FuzzParsePackage(f *testing.F) {
	pub, _ := fuzzKey(f)
	pkg, err := Encrypt(pub, plain())
	if err != nil {
		f.Fatal(err)
	}
	good, _ := pkg.Marshal()
	f.Add(good)
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"V":1,"extra":true}`))
	f.Add([]byte(`null`))
	f.Add([]byte(``))
	f.Add(append(append([]byte{}, good...), []byte(`{}`)...))
	f.Fuzz(func(t *testing.T, b []byte) {
		p, err := ParsePackage(b)
		if err != nil {
			return
		}
		m, err := p.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		q, err := ParsePackage(m)
		if err != nil || q != p {
			t.Fatalf("package does not round-trip: %+v vs %+v (%v)", p, q, err)
		}
	})
}

// FuzzDecryptWithS: untrusted package fields and an arbitrary shared secret. No panic; any plaintext returned
// belongs to the package header, and a modified ciphertext or bidder ID never authenticates.
func FuzzDecryptWithS(f *testing.F) {
	pub, shares := fuzzKey(f)
	pkg, err := Encrypt(pub, plain())
	if err != nil {
		f.Fatal(err)
	}
	k, _ := hex.DecodeString(pkg.K)
	var parts []opening.Partial
	for _, i := range []int{0, 1, 3, 4} {
		p, err := opening.PartialDecrypt(shares[i], k)
		if err != nil {
			f.Fatal(err)
		}
		parts = append(parts, p)
	}
	s, err := opening.Combine(pub, k, parts)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(pkg.TenderID, pkg.BidderID, pkg.Nonce, pkg.CT, 1, s)
	f.Add(pkg.TenderID, pkg.BidderID, pkg.Nonce, pkg.CT, 2, s)
	f.Add(pkg.TenderID, "B|x", pkg.Nonce, pkg.CT, 1, s)
	f.Add("", "", "", "", 0, []byte{})
	f.Add(pkg.TenderID, pkg.BidderID, "zz", "zz", 1, s)
	f.Add(pkg.TenderID, pkg.BidderID, pkg.Nonce, pkg.CT, 1, s[:31])
	f.Add(pkg.TenderID, pkg.BidderID, pkg.Nonce, strings.Repeat("00", 9000), 1, s)
	f.Add(pkg.TenderID, pkg.BidderID, pkg.Nonce, pkg.CT[:len(pkg.CT)-2], 1, s)
	f.Fuzz(func(t *testing.T, tender, bidder, nonce, ct string, ver int, sec []byte) {
		in := Package{V: ver, TenderID: tender, BidderID: bidder, K: pkg.K, Nonce: nonce, CT: ct}
		got, err := DecryptWithS(in, sec)
		if err != nil {
			return
		}
		if got.TenderID != tender || got.BidderID != bidder {
			t.Fatalf("decrypted content does not match the header: %+v", got)
		}
		// authenticity: any change of the ciphertext or of the bound identifiers must be refused. (The seed
		// package is generated per process, so this property must not compare against it.)
		c1, _ := hex.DecodeString(ct)
		c1[len(c1)-1] ^= 1
		forged := in
		forged.CT = hex.EncodeToString(c1)
		if _, err := DecryptWithS(forged, sec); err == nil {
			t.Fatal("a modified ciphertext authenticated")
		}
		moved := in
		moved.BidderID = bidder + "x"
		if _, err := DecryptWithS(moved, sec); err == nil {
			t.Fatal("a package moved to another bidder authenticated")
		}
	})
}

// FuzzEncryptRoundTrip: Encrypt then threshold decrypt returns the same plaintext, or Encrypt refuses the
// input with an error (never a panic and never a package that cannot be opened).
func FuzzEncryptRoundTrip(f *testing.F) {
	pub, shares := fuzzKey(f)
	f.Add("LGED-2026-0001", "B004", int64(900000), testSalt)
	f.Add("LGED-2026-0001", "B004", int64(1), testSalt)
	f.Add("LGED-2026-0001", "B004", int64(9223372036854775807), testSalt)
	f.Add("LGED-2026-0001", "B004", int64(0), testSalt)
	f.Add("LGED-2026-0001", "B004", int64(-5), testSalt)
	f.Add("LGED-2026-0001", "B|4", int64(5), testSalt)
	f.Add("LGED-2026-0001", "", int64(5), testSalt)
	f.Add("OTHER", "B004", int64(5), testSalt)
	f.Add("LGED-2026-0001", "B004", int64(5), "short")
	f.Add("LGED-2026-0001", strings.Repeat("é\"\\\n", 80), int64(5), testSalt)
	f.Fuzz(func(t *testing.T, tender, bidder string, price int64, salt string) {
		in := Plain{TenderID: tender, BidderID: bidder, Price: price, Salt: salt}
		pkg, err := Encrypt(pub, in)
		if err != nil {
			return
		}
		raw, err := pkg.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		if ctLen := len(pkg.CT) / 2; ctLen%padBlock != 16 { // GCM tag adds 16 bytes to a padded plaintext
			t.Fatalf("ciphertext length %d bytes is not padded to %d", ctLen, padBlock)
		}
		p2, err := ParsePackage(raw)
		if err != nil {
			t.Fatalf("own package does not parse: %v", err)
		}
		k, _ := hex.DecodeString(p2.K)
		var parts []opening.Partial
		for _, i := range []int{0, 2, 3, 4} {
			p, err := opening.PartialDecrypt(shares[i], k)
			if err != nil {
				t.Fatal(err)
			}
			parts = append(parts, p)
		}
		sec, err := opening.Combine(pub, k, parts)
		if err != nil {
			t.Fatal(err)
		}
		out, err := DecryptWithS(p2, sec)
		if err != nil {
			t.Fatalf("own package does not decrypt: %v", err)
		}
		if out != in {
			t.Fatalf("round trip changed the plaintext: %+v vs %+v", out, in)
		}
		// three holders must not be enough
		if _, err := opening.Combine(pub, k, parts[:3]); err == nil {
			t.Fatal("3 partials combined with threshold 4")
		}
	})
}

// FuzzPadPlain: padding keeps the content as a prefix and rounds up to the block size with spaces only.
func FuzzPadPlain(f *testing.F) {
	j, _ := json.Marshal(plain())
	f.Add(j)
	f.Add([]byte{})
	f.Add(bytes.Repeat([]byte{'x'}, padBlock))
	f.Add(bytes.Repeat([]byte{'x'}, padBlock+1))
	f.Fuzz(func(t *testing.T, b []byte) {
		in := append([]byte(nil), b...)
		out := padPlain(append([]byte(nil), b...))
		if len(out)%padBlock != 0 || len(out) < len(in) || len(out)-len(in) >= padBlock {
			t.Fatalf("bad padded length %d for input length %d", len(out), len(in))
		}
		if !bytes.Equal(out[:len(in)], in) || strings.Trim(string(out[len(in):]), " ") != "" {
			t.Fatal("padding altered the content or is not spaces")
		}
	})
}

// FuzzBidCommitment: commitments are deterministic 64-hex strings and depend on the price.
func FuzzBidCommitment(f *testing.F) {
	f.Add("T-1", "B001", int64(100), testSalt)
	f.Add("", "", int64(0), "")
	f.Add("a|b", "c", int64(-1), "|")
	f.Fuzz(func(t *testing.T, tender, bidder string, price int64, salt string) {
		c := BidCommitment(tender, bidder, price, salt)
		if len(c) != 64 {
			t.Fatalf("commitment length %d", len(c))
		}
		if _, err := hex.DecodeString(c); err != nil {
			t.Fatal(err)
		}
		if c != BidCommitment(tender, bidder, price, salt) {
			t.Fatal("commitment is not deterministic")
		}
		if price != 1<<62 && c == BidCommitment(tender, bidder, price+1, salt) {
			t.Fatal("price does not influence the commitment")
		}
		if e := EstimateCommitment(tender, price, salt); e == c {
			t.Fatal("estimate and bid commitments are not domain separated")
		}
	})
}
