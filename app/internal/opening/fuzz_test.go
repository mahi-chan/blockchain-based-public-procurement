package opening

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"testing"

	"filippo.io/edwards25519"
)

func fuzzSeedKey(f *testing.F) (PublicKey, []Share, []byte) {
	f.Helper()
	pub, shares, err := Generate("T-FUZZ", holders, 3)
	if err != nil {
		f.Fatal(err)
	}
	k := edwards25519.NewGeneratorPoint().Bytes()
	return pub, shares, k
}

// FuzzParsePublicKey: untrusted public.json. No panic; whatever is accepted is a valid key whose canonical
// form parses back to the same key (the on-chain hash anchor relies on that), and the group element is valid.
func FuzzParsePublicKey(f *testing.F) {
	pub, _, _ := fuzzSeedKey(f)
	good, _ := json.Marshal(pub)
	canon, _ := CanonicalBytes(pub)
	f.Add(good)
	f.Add(canon)
	f.Add([]byte(`{`))
	f.Add([]byte(``))
	f.Add([]byte(`null`))
	f.Add([]byte(`{"tenderID":"T","threshold":-1,"n":-1,"pub":"","holders":[]}`))
	f.Add([]byte(`{"tenderID":"T","threshold":9223372036854775807,"n":9223372036854775807,"pub":"00","holders":[]}`))
	f.Add(append(append([]byte{}, good...), '{', '}'))
	f.Fuzz(func(t *testing.T, b []byte) {
		got, err := ParsePublicKey(b)
		if err != nil {
			return
		}
		if err := checkPublicKey(got); err != nil {
			t.Fatalf("accepted key fails checkPublicKey: %v", err)
		}
		if _, err := parsePoint(got.Pub); err != nil {
			t.Fatalf("accepted key has an invalid point: %v", err)
		}
		cb, err := CanonicalBytes(got)
		if err != nil {
			t.Fatal(err)
		}
		again, err := ParsePublicKey(cb)
		if err != nil {
			t.Fatalf("canonical form of an accepted key is rejected: %v", err)
		}
		cb2, _ := CanonicalBytes(again)
		if !bytes.Equal(cb, cb2) {
			t.Fatal("canonical form is not a fixed point")
		}
		h1, err1 := KeyHash(got)
		h2, err2 := KeyHash(again)
		if err1 != nil || err2 != nil || h1 != h2 || len(h1) != 64 {
			t.Fatalf("key hash unstable: %q %q %v %v", h1, h2, err1, err2)
		}
	})
}

// FuzzParseShare: untrusted share file. No panic; accepted shares have a canonical scalar and a sane index.
func FuzzParseShare(f *testing.F) {
	_, shares, k := fuzzSeedKey(f)
	good, _ := json.Marshal(shares[0])
	f.Add(good)
	f.Add([]byte(`{"tenderID":"T","holder":"h","index":0,"scalar":"zz"}`))
	f.Add([]byte(`{"tenderID":"T","holder":"h","index":-1,"scalar":""}`))
	f.Add([]byte(`{"tenderID":"T","holder":"h","index":0,"scalar":"` + hex.EncodeToString(bytes.Repeat([]byte{0xff}, 32)) + `"}`))
	f.Add([]byte(`[]`))
	f.Fuzz(func(t *testing.T, b []byte) {
		s, err := ParseShare(b)
		if err != nil {
			return
		}
		raw, err := hex.DecodeString(s.Scalar)
		if err != nil || len(raw) != 32 {
			t.Fatalf("accepted share has a bad scalar %q", s.Scalar)
		}
		if _, err := edwards25519.NewScalar().SetCanonicalBytes(raw); err != nil {
			t.Fatalf("accepted share has a non-canonical scalar: %v", err)
		}
		if s.TenderID == "" || s.Holder == "" || s.Index < 0 || s.Index >= MaxHolders {
			t.Fatalf("accepted share has bad fields: %+v", s)
		}
		// an accepted share must be usable without panicking
		if _, err := PartialDecrypt(s, k); err != nil {
			t.Fatalf("PartialDecrypt with an accepted share failed: %v", err)
		}
	})
}

// FuzzParsePartial: untrusted partial decryption file. Accepted partials carry a valid subgroup point.
func FuzzParsePartial(f *testing.F) {
	_, shares, k := fuzzSeedKey(f)
	p, err := PartialDecrypt(shares[0], k)
	if err != nil {
		f.Fatal(err)
	}
	good, _ := json.Marshal(p)
	f.Add(good)
	f.Add([]byte(`{"tenderID":"T","holder":"h","index":0,"d":"00"}`))
	f.Add([]byte(`{"tenderID":"T","holder":"h","index":0,"d":"` + hex.EncodeToString(edwards25519.NewIdentityPoint().Bytes()) + `"}`))
	f.Add([]byte(`nope`))
	f.Fuzz(func(t *testing.T, b []byte) {
		got, err := ParsePartial(b)
		if err != nil {
			return
		}
		if _, err := parsePoint(got.D); err != nil {
			t.Fatalf("accepted partial has an invalid point: %v", err)
		}
	})
}

// FuzzParsePoint: untrusted 32-byte group element. Only canonical, non-identity, prime-order points pass,
// and an accepted point re-encodes to exactly the input.
func FuzzParsePoint(f *testing.F) {
	f.Add(edwards25519.NewGeneratorPoint().Bytes())
	f.Add(edwards25519.NewIdentityPoint().Bytes())
	f.Add(make([]byte, 32))
	f.Add(bytes.Repeat([]byte{0xff}, 32))
	f.Add([]byte{0x01})
	f.Add([]byte{})
	// order-2 torsion point (0, -1): a small-subgroup element that must be refused
	tors := make([]byte, 32)
	tors[0] = 0xec
	for i := 1; i < 31; i++ {
		tors[i] = 0xff
	}
	tors[31] = 0x7f
	f.Add(tors)
	f.Fuzz(func(t *testing.T, b []byte) {
		p, err := ParsePoint(b)
		if err != nil {
			return
		}
		if len(b) != 32 || !bytes.Equal(p.Bytes(), b) {
			t.Fatalf("accepted point does not round-trip: % x", b)
		}
		if p.Equal(edwards25519.NewIdentityPoint()) == 1 {
			t.Fatal("identity accepted")
		}
		if _, err := parsePoint(hex.EncodeToString(b)); err != nil {
			t.Fatalf("hex form of an accepted point is rejected: %v", err)
		}
	})
}
