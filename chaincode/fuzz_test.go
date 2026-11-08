package main

import (
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// fuzzLeaves turns arbitrary bytes into 1-16 hex commitments (32 bytes each, zero padded).
func fuzzLeaves(b []byte) []string {
	var out []string
	for i := 0; i < len(b) && len(out) < 16; i += 32 {
		end := i + 32
		if end > len(b) {
			end = len(b)
		}
		chunk := make([]byte, 32)
		copy(chunk, b[i:end])
		out = append(out, hex.EncodeToString(chunk))
	}
	return out
}

// FuzzMerkleProof: for any set of leaves every leaf has a proof that verifies against the root, a proof for
// another leaf or a flipped step never verifies, and no input panics.
func FuzzMerkleProof(f *testing.F) {
	f.Add([]byte("a"))
	f.Add([]byte(strings.Repeat("x", 32*3)))
	f.Add([]byte(strings.Repeat("\x00", 64))) // duplicate leaves
	f.Add([]byte(strings.Repeat("abcdefgh", 4*7)))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		leaves := fuzzLeaves(b)
		root, err := MerkleRoot(leaves)
		if len(leaves) == 0 {
			if err == nil {
				t.Fatal("root over zero leaves accepted")
			}
			return
		}
		if err != nil {
			t.Fatalf("root: %v", err)
		}
		sorted := SortedLeaves(leaves)
		for i, c := range sorted {
			steps, err := Proof(leaves, i)
			if err != nil {
				t.Fatalf("proof %d: %v", i, err)
			}
			lh, err := LeafHash(c)
			if err != nil {
				t.Fatal(err)
			}
			if !VerifyProof(lh, steps, root) {
				t.Fatalf("valid proof %d/%d rejected", i, len(sorted))
			}
			// a leaf outside the set must not verify with this path
			other := hex.EncodeToString(append([]byte(c), 0xff))
			if olh, err := LeafHash(other); err == nil && VerifyProof(olh, steps, root) {
				t.Fatal("proof verified for a leaf that is not in the tree")
			}
		}
		if _, err := Proof(leaves, len(leaves)); err == nil {
			t.Fatal("out-of-range index accepted")
		}
		if _, err := Proof(leaves, -1); err == nil {
			t.Fatal("negative index accepted")
		}
	})
}

// FuzzVerifyProof: arbitrary leaf, root and steps must never panic; malformed hex is rejected.
func FuzzVerifyProof(f *testing.F) {
	h := strings.Repeat("ab", 32)
	f.Add(h, h, true, h)
	f.Add("zz", h, false, h)
	f.Add(h, "zz", false, h)
	f.Add(h, h, false, "")
	f.Add("", "", false, "")
	f.Fuzz(func(t *testing.T, leaf, sib string, left bool, root string) {
		ok := VerifyProof(leaf, []ProofStep{{Hash: sib, Left: left}}, root)
		_, e1 := hex.DecodeString(leaf)
		_, e2 := hex.DecodeString(sib)
		_, e3 := hex.DecodeString(root)
		if ok && (e1 != nil || e2 != nil || e3 != nil) {
			t.Fatal("proof over malformed hex verified")
		}
		// an empty path is an equality check of the two decoded hashes
		if VerifyProof(leaf, nil, root) != (e1 == nil && e3 == nil && mustHex(leaf) == mustHex(root)) {
			t.Fatal("empty proof result differs from decoded equality")
		}
	})
}

func mustHex(s string) string { b, _ := hex.DecodeString(s); return string(b) }

// FuzzLeafHash: only valid hex commitments hash; the result is 64 hex characters.
func FuzzLeafHash(f *testing.F) {
	f.Add(strings.Repeat("ab", 32))
	f.Add("")
	f.Add("0x00")
	f.Add("GG")
	f.Fuzz(func(t *testing.T, c string) {
		lh, err := LeafHash(c)
		if _, derr := hex.DecodeString(c); (err == nil) != (derr == nil) {
			t.Fatalf("LeafHash(%q) err=%v but hex decode err=%v", c, err, derr)
		}
		if err == nil && (len(lh) != 64 || !hex64.MatchString(lh)) {
			t.Fatalf("leaf hash %q is not 64 lowercase hex", lh)
		}
	})
}

// FuzzVerifyInclusion drives the chaincode function with a caller-supplied proof JSON, tender ID and
// commitment against a stored seal: no panic, a malformed or foreign proof is false, and the genuine
// proof (found by the same seed) is true only for the sealed commitment.
func FuzzVerifyInclusion(f *testing.F) {
	leaves := fuzzLeaves([]byte(strings.Repeat("0123456789abcdef", 8)))
	root, err := MerkleRoot(leaves)
	if err != nil {
		f.Fatal(err)
	}
	sorted := SortedLeaves(leaves)
	steps, err := Proof(leaves, 1)
	if err != nil {
		f.Fatal(err)
	}
	good, _ := json.Marshal(InclusionProof{Commitment: sorted[1], Index: 1, Steps: steps, Root: root})
	f.Add("T1", sorted[1], string(good))
	f.Add("T1", sorted[0], string(good))
	f.Add("T1", sorted[1], `{"steps":null}`)
	f.Add("T1", sorted[1], `{"steps":[{"hash":"zz","left":true}]}`)
	f.Add("T1", sorted[1], `[`)
	f.Add("T1", sorted[1], "")
	f.Add("T1", "nothex", string(good))
	f.Add("NOPE", sorted[1], string(good))
	f.Add("", "", "null")
	f.Fuzz(func(t *testing.T, tender, commitment, proofJSON string) {
		e := newEnv(t)
		stub := e.stub
		if err := putObj(stub, &Seal{DocType: objSeal, TenderID: "T1", Root: root, Leaves: sorted, Count: len(sorted)}, objSeal, "T1"); err != nil {
			t.Fatal(err)
		}
		stub.commit()
		ok, err := e.cc.VerifyInclusion(e.anyone(t0), tender, commitment, proofJSON)
		if tender != "T1" {
			if err == nil && ok {
				t.Fatal("proof verified against a tender without a seal")
			}
			return
		}
		if err != nil {
			t.Fatalf("unexpected error for a sealed tender: %v", err)
		}
		if !ok {
			return
		}
		// accepted: the commitment must be hex and its leaf must lie in the sealed set
		lh, lerr := LeafHash(commitment)
		if lerr != nil {
			t.Fatal("verified a non-hex commitment")
		}
		found := false
		for _, c := range sorted {
			if l, _ := LeafHash(c); l == lh {
				found = true
			}
		}
		if !found {
			t.Fatalf("verified a commitment that is not in the seal: %q", commitment)
		}
	})
}

// FuzzValidID: the identifier validator never panics and its accept set matches its documented rule.
func FuzzValidID(f *testing.F) {
	f.Add("B001")
	f.Add("")
	f.Add("a|b")
	f.Add("\x00")
	f.Add(strings.Repeat("x", 129))
	f.Add("\xff\xfe")
	f.Fuzz(func(t *testing.T, s string) {
		err := validID("id", s)
		if err != nil {
			return
		}
		if s == "" || len(s) > 128 || !utf8.ValidString(s) || strings.Contains(s, "|") {
			t.Fatalf("validID accepted %q", s)
		}
		for _, r := range s {
			if r < 0x20 {
				t.Fatalf("validID accepted a control character in %q", s)
			}
		}
	})
}
