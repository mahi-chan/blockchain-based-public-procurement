package sealed

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"filippo.io/edwards25519"

	"pcbd/internal/opening"
)

// Package is an encrypted bid (report section 4.4, Fig 7): hybrid ElGamal key
// encapsulation on Ed25519 plus AES-256-GCM. K = rG is the encapsulation, the
// AES key is SHA256("PCBD-PKG-v1" || S) with S = rP (P the tender opening
// key), and the GCM additional data is tenderID|bidderID, so a package cannot be
// moved to another tender or bidder. All binary fields are hex.
type Package struct {
	V        int
	TenderID string
	BidderID string
	K        string
	Nonce    string
	CT       string
}

// Plain is the content of a package: everything needed to open the on-chain
// commitment.
type Plain struct {
	TenderID string
	BidderID string
	Price    int64
	Salt     string
}

// String omits the salt so a Plain in a log line does not leak it.
func (p Plain) String() string {
	return fmt.Sprintf("Plain{tender=%s bidder=%s price=%d}", p.TenderID, p.BidderID, p.Price)
}

const (
	packageVersion = 1
	keyDomain      = "PCBD-PKG-v1"
	// maxPlainLen bounds the decrypted JSON; a bid is well below 1 KiB.
	maxPlainLen = 4096
	padBlock    = 256
)

var errAuth = errors.New("package authentication failed")

func deriveKey(s []byte) []byte {
	h := sha256.New()
	h.Write([]byte(keyDomain))
	h.Write(s)
	return h.Sum(nil)
}

// aad is tenderID|bidderID; neither ID may contain '|' (the chaincode forbids it
// in bidder IDs), otherwise ("a|b","c") and ("a","b|c") would share an AAD.
func aad(tenderID, bidderID string) ([]byte, error) {
	for _, v := range []string{tenderID, bidderID} {
		if v == "" || strings.Contains(v, "|") || !utf8.ValidString(v) {
			return nil, fmt.Errorf("invalid identifier %q in package (empty, not UTF-8, or contains '|')", v)
		}
	}
	return []byte(tenderID + "|" + bidderID), nil
}

// padPlain pads the JSON plaintext with spaces to a multiple of padBlock bytes
// (256, far above a normal bid), so the ciphertext length does not reveal the
// number of digits of the price.
func padPlain(b []byte) []byte {
	n := (len(b) + padBlock - 1) / padBlock * padBlock
	return append(b, bytes.Repeat([]byte{' '}, n-len(b))...)
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Encrypt seals p to the tender opening key.
func Encrypt(pub opening.PublicKey, p Plain) (Package, error) {
	if p.TenderID != pub.TenderID {
		return Package{}, fmt.Errorf("bid is for tender %q but the opening key is for %q", p.TenderID, pub.TenderID)
	}
	if p.Price <= 0 {
		return Package{}, errors.New("price must be positive")
	}
	if salt, err := hex.DecodeString(p.Salt); err != nil || len(salt) != 32 {
		return Package{}, errors.New("salt must be 64 hex characters")
	}
	ad, err := aad(p.TenderID, p.BidderID)
	if err != nil {
		return Package{}, err
	}
	pb, err := hex.DecodeString(pub.Pub)
	if err != nil {
		return Package{}, fmt.Errorf("opening public key is not hex: %w", err)
	}
	pt, err := opening.ParsePoint(pb)
	if err != nil {
		return Package{}, fmt.Errorf("opening public key: %w", err)
	}
	var seed [64]byte
	if _, err := rand.Read(seed[:]); err != nil {
		return Package{}, err
	}
	r, err := edwards25519.NewScalar().SetUniformBytes(seed[:])
	if err != nil {
		return Package{}, err
	}
	k := new(edwards25519.Point).ScalarBaseMult(r)
	s := new(edwards25519.Point).ScalarMult(r, pt)
	aead, err := newGCM(deriveKey(s.Bytes()))
	if err != nil {
		return Package{}, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return Package{}, err
	}
	pj, err := json.Marshal(p)
	if err != nil {
		return Package{}, err
	}
	pj = padPlain(pj)
	return Package{V: packageVersion, TenderID: p.TenderID, BidderID: p.BidderID,
		K: hex.EncodeToString(k.Bytes()), Nonce: hex.EncodeToString(nonce),
		CT: hex.EncodeToString(aead.Seal(nil, nonce, pj, ad))}, nil
}

// DecryptWithS opens a package with the shared point S (32 bytes) recovered by
// opening.Combine. Any modification of the ciphertext, nonce, K, tender ID or
// bidder ID, and a wrong S, give "package authentication failed".
func DecryptWithS(pkg Package, s []byte) (Plain, error) {
	var zero Plain
	if pkg.V != packageVersion {
		return zero, fmt.Errorf("unsupported package version %d", pkg.V)
	}
	if len(s) != 32 {
		return zero, errors.New("shared point S must be 32 bytes")
	}
	ad, err := aad(pkg.TenderID, pkg.BidderID)
	if err != nil {
		return zero, err
	}
	nonce, err := hex.DecodeString(pkg.Nonce)
	if err != nil {
		return zero, fmt.Errorf("package nonce is not hex: %w", err)
	}
	ct, err := hex.DecodeString(pkg.CT)
	if err != nil {
		return zero, fmt.Errorf("package ciphertext is not hex: %w", err)
	}
	aead, err := newGCM(deriveKey(s))
	if err != nil {
		return zero, err
	}
	if len(nonce) != aead.NonceSize() || len(ct) < aead.Overhead() || len(ct) > maxPlainLen+aead.Overhead() {
		return zero, errors.New("malformed package: bad nonce or ciphertext length")
	}
	pt, err := aead.Open(nil, nonce, ct, ad)
	if err != nil {
		return zero, errAuth
	}
	var p Plain
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimRight(pt, " ")))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return zero, fmt.Errorf("package content is not valid: %w", err)
	}
	if p.TenderID != pkg.TenderID || p.BidderID != pkg.BidderID {
		return zero, errors.New("package content does not match its header")
	}
	return p, nil
}

// Marshal is the exact byte form stored in IPFS.
func (p Package) Marshal() ([]byte, error) { return json.Marshal(p) }

// ParsePackage reads a package, rejecting unknown fields.
func ParsePackage(b []byte) (Package, error) {
	var p Package
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, fmt.Errorf("not a bid package: %w", err)
	}
	return p, nil
}
