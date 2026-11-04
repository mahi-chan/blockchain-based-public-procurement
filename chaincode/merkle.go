package main

// Pure, deterministic Merkle and commitment code (no ledger access).
//
// Tree layout (RFC 6962-style domain separation):
//   leaf = SHA-256(0x00 || commitmentBytes)   commitmentBytes = hex-decoded bid commitment
//   node = SHA-256(0x01 || left || right)
// Leaves are sorted by commitment hex before building. An odd node at a level is
// promoted unchanged to the next level.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
)

// ProofStep is one sibling on the path from a leaf to the root.
// Left is true when the sibling hash is the LEFT operand of the parent hash.
type ProofStep struct {
	Hash string `json:"hash"`
	Left bool   `json:"left"`
}

// BidCommitment returns hex SHA-256 of "PCBD-BID-v1|tenderID|bidderID|price|salt".
func BidCommitment(tenderID, bidderID string, price int64, salt string) string {
	return sha256Hex("PCBD-BID-v1|" + tenderID + "|" + bidderID + "|" + strconv.FormatInt(price, 10) + "|" + salt)
}

// EstimateCommitment returns hex SHA-256 of "PCBD-EST-v1|tenderID|estimate|salt".
func EstimateCommitment(tenderID string, estimate int64, salt string) string {
	return sha256Hex("PCBD-EST-v1|" + tenderID + "|" + strconv.FormatInt(estimate, 10) + "|" + salt)
}

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// SortedLeaves returns a sorted copy of the commitments (the order used by the tree).
func SortedLeaves(leaves []string) []string {
	out := append([]string(nil), leaves...)
	sort.Strings(out)
	return out
}

// LeafHash returns the hex leaf hash of a hex commitment.
func LeafHash(commitment string) (string, error) {
	b, err := hex.DecodeString(commitment)
	if err != nil {
		return "", fmt.Errorf("commitment is not hex: %w", err)
	}
	h := sha256.Sum256(append([]byte{0x00}, b...))
	return hex.EncodeToString(h[:]), nil
}

func nodeHash(l, r []byte) []byte {
	buf := make([]byte, 0, 1+len(l)+len(r))
	buf = append(buf, 0x01)
	buf = append(buf, l...)
	buf = append(buf, r...)
	h := sha256.Sum256(buf)
	return h[:]
}

func leafLevel(leaves []string) ([][]byte, error) {
	level := make([][]byte, 0, len(leaves))
	for _, c := range SortedLeaves(leaves) {
		lh, err := LeafHash(c)
		if err != nil {
			return nil, err
		}
		b, _ := hex.DecodeString(lh)
		level = append(level, b)
	}
	return level, nil
}

func nextLevel(level [][]byte) [][]byte {
	next := make([][]byte, 0, (len(level)+1)/2)
	for i := 0; i < len(level); i += 2 {
		if i+1 < len(level) {
			next = append(next, nodeHash(level[i], level[i+1]))
		} else {
			next = append(next, level[i]) // odd node promoted unchanged
		}
	}
	return next
}

// MerkleRoot returns the hex root over the given hex commitments (input order is irrelevant).
func MerkleRoot(leaves []string) (string, error) {
	if len(leaves) == 0 {
		return "", fmt.Errorf("cannot build a Merkle tree over zero leaves")
	}
	level, err := leafLevel(leaves)
	if err != nil {
		return "", err
	}
	for len(level) > 1 {
		level = nextLevel(level)
	}
	return hex.EncodeToString(level[0]), nil
}

// Proof returns the inclusion proof for the leaf at `index` of the SORTED leaf list.
func Proof(leaves []string, index int) ([]ProofStep, error) {
	if index < 0 || index >= len(leaves) {
		return nil, fmt.Errorf("leaf index %d out of range [0,%d)", index, len(leaves))
	}
	level, err := leafLevel(leaves)
	if err != nil {
		return nil, err
	}
	steps := []ProofStep{}
	idx := index
	for len(level) > 1 {
		if idx%2 == 1 {
			steps = append(steps, ProofStep{Hash: hex.EncodeToString(level[idx-1]), Left: true})
		} else if idx+1 < len(level) {
			steps = append(steps, ProofStep{Hash: hex.EncodeToString(level[idx+1]), Left: false})
		} // else: promoted, no sibling at this level
		level = nextLevel(level)
		idx /= 2
	}
	return steps, nil
}

// VerifyProof recomputes the root from a hex leaf hash and the proof steps.
func VerifyProof(leafHash string, steps []ProofStep, root string) bool {
	cur, err := hex.DecodeString(leafHash)
	if err != nil {
		return false
	}
	for _, s := range steps {
		sib, err := hex.DecodeString(s.Hash)
		if err != nil {
			return false
		}
		if s.Left {
			cur = nodeHash(sib, cur)
		} else {
			cur = nodeHash(cur, sib)
		}
	}
	want, err := hex.DecodeString(root)
	if err != nil {
		return false
	}
	return bytes.Equal(cur, want)
}
