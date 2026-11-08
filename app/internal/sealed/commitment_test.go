package sealed

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"testing"
)

const testSalt = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// chaincodeSHA mirrors chaincode/merkle.go sha256Hex so the cross-check does
// not rely only on a literal copied from our own output.
func chaincodeSHA(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func TestBidCommitmentMatchesChaincode(t *testing.T) {
	got := BidCommitment("LGED-2026-0001", "B001", 950000, testSalt)
	if got != "519935d34ba3ea8687bcafeb17d3f24350a0431225f1d23515818eba74a18933" {
		t.Fatal(got)
	}
	want := chaincodeSHA("PCBD-BID-v1|" + "LGED-2026-0001" + "|" + "B001" + "|" + strconv.FormatInt(950000, 10) + "|" + testSalt)
	if got != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestEstimateCommitmentMatchesChaincode(t *testing.T) {
	got := EstimateCommitment("LGED-2026-0001", 1000000, testSalt)
	if got != "8472ed9ca2321b6b8fe531d0379c37ff11803c22e50e2bab95c66516095b52df" {
		t.Fatal(got)
	}
	want := chaincodeSHA("PCBD-EST-v1|" + "LGED-2026-0001" + "|" + "1000000" + "|" + testSalt)
	if got != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestNewSaltIs64Hex(t *testing.T) {
	a, err := NewSalt()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewSalt()
	if len(a) != 64 {
		t.Fatalf("len %d", len(a))
	}
	if _, err := hex.DecodeString(a); err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("two salts equal")
	}
}
