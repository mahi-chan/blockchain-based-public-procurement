// Package sealed builds the hash commitments used by the ProcureContract
// chaincode and keeps the bidder's local secrets (price and salt).
package sealed

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

// BidCommitment returns hex SHA-256 of "PCBD-BID-v1|tenderID|bidderID|price|salt".
// It must stay byte-identical to BidCommitment in chaincode/merkle.go.
func BidCommitment(tenderID, bidderID string, price int64, salt string) string {
	return sha256Hex("PCBD-BID-v1|" + tenderID + "|" + bidderID + "|" + strconv.FormatInt(price, 10) + "|" + salt)
}

// EstimateCommitment returns hex SHA-256 of "PCBD-EST-v1|tenderID|estimate|salt".
// It must stay byte-identical to EstimateCommitment in chaincode/merkle.go.
func EstimateCommitment(tenderID string, estimate int64, salt string) string {
	return sha256Hex("PCBD-EST-v1|" + tenderID + "|" + strconv.FormatInt(estimate, 10) + "|" + salt)
}

// NewSalt returns 32 random bytes from crypto/rand as 64 lowercase hex chars.
func NewSalt() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
