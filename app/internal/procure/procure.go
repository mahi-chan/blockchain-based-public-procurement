// Package procure holds the tender-document and opening-key trust checks shared by the pcbd CLI and the portal,
// so both refuse exactly the same documents, keys and packages.
package procure

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"pcbd/internal/fabric"
	"pcbd/internal/opening"
	"pcbd/internal/sealed"
)

// Evaluator is the read-only part of a ledger session.
type Evaluator interface {
	Evaluate(fn string, args ...string) ([]byte, error)
}

// Store is IPFS as these checks use it.
type Store interface {
	Add([]byte) (string, error)
	Cat(string) ([]byte, error)
}

// EstimateKey is the "bidder" name under which the PE's estimate secret is stored.
const EstimateKey = "ESTIMATE"

// DefaultHolders is the opening committee: one PE share plus BPPA, CAG, ACC and BCC (3-of-5).
const DefaultHolders = "lged/toc1,bppa/toc-bppa,cag/toc-cag,acc/toc-acc,bcc/toc-bcc"

// TenderDocument is the published tender file. Its SHA-256 is the docHash on
// chain, so the opening key is bound to the tender without a chaincode change.
type TenderDocument struct {
	Title       string            `json:"title"`
	Method      string            `json:"method"`
	OpeningKey  opening.PublicKey `json:"openingKey"`
	Attachments []string          `json:"attachments"`
}

// TrustedKey returns the opening public key a bidder or committee may rely on:
// the one inside the tender document whose SHA-256 is the docHash the chain
// holds for the tender (the chain stores no CID, so the caller names it). If a
// local key is given it must be identical to the registered one.
func TrustedKey(l Evaluator, s Store, tender, docCID string, local *opening.PublicKey) (opening.PublicKey, error) {
	var zero opening.PublicKey
	res, err := l.Evaluate("GetTender", tender)
	if err != nil {
		return zero, err
	}
	var t struct {
		DocHash string `json:"docHash"`
	}
	if err := json.Unmarshal(res, &t); err != nil || t.DocHash == "" {
		return zero, fmt.Errorf("unexpected GetTender response for %s (no docHash)", tender)
	}
	doc, err := s.Cat(docCID)
	if err != nil {
		return zero, err
	}
	if sum := sha256.Sum256(doc); hex.EncodeToString(sum[:]) != t.DocHash {
		return zero, fmt.Errorf("the document at %s does not hash to the docHash of tender %s on chain; refusing its opening key", docCID, tender)
	}
	var td TenderDocument
	if err := json.Unmarshal(doc, &td); err != nil {
		return zero, fmt.Errorf("tender document at %s: %w", docCID, err)
	}
	kj, err := json.Marshal(td.OpeningKey)
	if err != nil {
		return zero, err
	}
	pub, err := opening.ParsePublicKey(kj)
	if err != nil {
		return zero, fmt.Errorf("tender document at %s: %w", docCID, err)
	}
	if pub.TenderID != tender {
		return zero, fmt.Errorf("the opening key in the tender document is for tender %q, not %q", pub.TenderID, tender)
	}
	// The authority is the BPPA registration, not the PE-written document.
	registered, err := l.Evaluate("GetOpeningKey", tender)
	if err != nil {
		if strings.Contains(fabric.ErrorMessage(err), "no opening key registered") { // chaincode's message
			return zero, fmt.Errorf("no registered opening key for tender %s: %w", tender, err)
		}
		return zero, err
	}
	var rk struct {
		SHA256 string `json:"sha256"`
	}
	if err := json.Unmarshal(registered, &rk); err != nil || rk.SHA256 == "" {
		return zero, fmt.Errorf("unexpected GetOpeningKey response for %s", tender)
	}
	got, err := opening.KeyHash(pub)
	if err != nil {
		return zero, err
	}
	if got != rk.SHA256 {
		return zero, fmt.Errorf("the opening key in the tender document (sha256 %s) is not the key registered on chain by BPPA (%s); refusing it", got, rk.SHA256)
	}
	if local != nil {
		if lh, err := opening.KeyHash(*local); err != nil || lh != rk.SHA256 {
			return zero, fmt.Errorf("the local public key differs from the opening key registered on chain")
		}
	}
	return pub, nil
}

// OpenedStatus lists the tender statuses at or after OPENED on the normal path
// (FAILED is excluded: it is also the outcome of a close without bids).
func OpenedStatus(s string) bool {
	switch s {
	case "OPENED", "EVALUATED", "AWARD_PROPOSED", "UNDER_REVIEW", "AWARDED", "CONTRACTED":
		return true
	}
	return false
}

// RequireOpened is the client-side guard of rule R7: partial decryptions are only
// made and combined once the chain shows the tender OPENED. It is a convenience
// and an audit aid, not a cryptographic guarantee (a holder can compute a partial
// with other software); the on-chain approvals are the real record.
func RequireOpened(l Evaluator, tender string) error {
	res, err := l.Evaluate("GetTender", tender)
	if err != nil {
		return err
	}
	var t struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(res, &t); err != nil {
		return fmt.Errorf("unexpected GetTender response: %w", err)
	}
	if !OpenedStatus(t.Status) {
		return fmt.Errorf("tender %s is %s, opening needs OPENED", tender, t.Status)
	}
	return nil
}

// ChainBid is the part of a bid the clients read.
type ChainBid struct {
	Commitment string `json:"commitment"`
	PackageCID string `json:"packageCID"`
	Status     string `json:"status"`
}

// FetchPackage reads the bid from the ledger and its package from IPFS.
func FetchPackage(l Evaluator, s Store, tender, bidder string) (ChainBid, sealed.Package, error) {
	var b ChainBid
	res, err := l.Evaluate("GetBid", tender, bidder)
	if err != nil {
		return b, sealed.Package{}, err
	}
	if err := json.Unmarshal(res, &b); err != nil {
		return b, sealed.Package{}, fmt.Errorf("unexpected GetBid response: %w", err)
	}
	if b.PackageCID == "" {
		return b, sealed.Package{}, fmt.Errorf("bid %s/%s has no package CID on chain", tender, bidder)
	}
	raw, err := s.Cat(b.PackageCID)
	if err != nil {
		return b, sealed.Package{}, err
	}
	pkg, err := sealed.ParsePackage(raw)
	if err != nil {
		return b, pkg, err
	}
	if pkg.TenderID != tender || pkg.BidderID != bidder {
		return b, pkg, fmt.Errorf("the package at %s is for %s/%s, not %s/%s", b.PackageCID, pkg.TenderID, pkg.BidderID, tender, bidder)
	}
	return b, pkg, nil
}
