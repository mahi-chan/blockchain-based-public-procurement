package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
)

func commit(i int) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("leaf-%d", i)))
	return hex.EncodeToString(h[:])
}

func commits(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = commit(i)
	}
	return out
}

func TestMerkleProofsVerifyForAllLeaves(t *testing.T) {
	for _, n := range []int{1, 2, 3, 4, 5, 6, 7, 8, 9} {
		leaves := commits(n)
		root, err := MerkleRoot(leaves)
		if err != nil {
			t.Fatalf("n=%d root: %v", n, err)
		}
		sorted := SortedLeaves(leaves)
		for i, c := range sorted {
			steps, err := Proof(leaves, i)
			if err != nil {
				t.Fatalf("n=%d i=%d proof: %v", n, i, err)
			}
			lh, _ := LeafHash(c)
			if !VerifyProof(lh, steps, root) {
				t.Errorf("n=%d i=%d: valid proof rejected", n, i)
			}
			// tampered leaf must fail
			bad, _ := LeafHash(commit(1000 + i))
			if VerifyProof(bad, steps, root) {
				t.Errorf("n=%d i=%d: tampered leaf accepted", n, i)
			}
		}
	}
}

func TestMerkleOrderIndependentAndDomainSeparated(t *testing.T) {
	a := commits(5)
	b := []string{a[3], a[0], a[4], a[1], a[2]}
	ra, _ := MerkleRoot(a)
	rb, _ := MerkleRoot(b)
	if ra != rb {
		t.Fatal("root depends on input order")
	}
	// single leaf: root equals leaf hash, which is not a plain sha256 of the commitment
	r1, _ := MerkleRoot(a[:1])
	lh, _ := LeafHash(a[0])
	raw, _ := hex.DecodeString(a[0])
	plain := sha256.Sum256(raw)
	if r1 != lh || r1 == hex.EncodeToString(plain[:]) {
		t.Fatal("leaf domain separation missing")
	}
}

func TestMerkleErrors(t *testing.T) {
	if _, err := MerkleRoot(nil); err == nil {
		t.Error("empty set must error")
	}
	if _, err := MerkleRoot([]string{"zz"}); err == nil {
		t.Error("bad hex must error")
	}
	if _, err := Proof(commits(3), 3); err == nil {
		t.Error("index out of range must error")
	}
	if _, err := Proof(commits(3), -1); err == nil {
		t.Error("negative index must error")
	}
	if _, err := Proof([]string{"zz"}, 0); err == nil {
		t.Error("bad hex proof must error")
	}
	if VerifyProof("zz", nil, "00") {
		t.Error("bad leaf hex accepted")
	}
	lh, _ := LeafHash(commit(0))
	if VerifyProof(lh, []ProofStep{{Hash: "zz"}}, lh) {
		t.Error("bad step hex accepted")
	}
}

func TestCommitmentFormats(t *testing.T) {
	salt := "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
	got := BidCommitment("T1", "B1", 1000, salt)
	sum := sha256.Sum256([]byte("PCBD-BID-v1|T1|B1|1000|" + salt))
	if got != hex.EncodeToString(sum[:]) {
		t.Fatal("bid commitment format")
	}
	got = EstimateCommitment("T1", 5000, salt)
	sum = sha256.Sum256([]byte("PCBD-EST-v1|T1|5000|" + salt))
	if got != hex.EncodeToString(sum[:]) {
		t.Fatal("estimate commitment format")
	}
}
