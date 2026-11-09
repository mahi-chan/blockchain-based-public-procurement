package jws

import (
	"crypto/sha256"
	"encoding/hex"
)

// Issuers and key IDs of the two oracle simulators. The verifier pins both.
const (
	BankIssuer = "BankOracleMSP"
	BankKid    = "bank-es256-1"
	IBASIssuer = "FinanceMSP"
	IBASKid    = "ibas-es256-1"
	// Lifetime is the exp-iat of every attestation, in seconds.
	Lifetime = 600
)

// Attestation is the payload of every oracle JWS. It names no person: only tender and bidder IDs,
// amounts and hashes. Bank guarantees fill BidderID, Amount and ValidUntil; performance securities
// fill Amount; IBAS payment advice fills N and EvidenceHash.
type Attestation struct {
	Claims
	TenderID     string `json:"tenderID"`
	BidderID     string `json:"bidderID,omitempty"`
	Amount       int64  `json:"amount,omitempty"`
	ValidUntil   int64  `json:"validUntil,omitempty"`
	N            int    `json:"n,omitempty"`
	EvidenceHash string `json:"evidenceHash,omitempty"`
}

// ChainRef is the reference recorded on the ledger for an attestation: "<serial>.<sha256 of the
// compact JWS>". The ledger holds the hash, never the document.
func ChainRef(serial, token string) string {
	sum := sha256.Sum256([]byte(token))
	return serial + "." + hex.EncodeToString(sum[:])
}
