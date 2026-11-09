package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"pcbd/internal/jws"
)

const maxAttestationFile = 8 << 10

func readLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path) // #nosec G304 -- operator-supplied --jws/--pub file; size-limited, then signature- and hash-checked
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, limit)
	}
	return data, nil
}

func readECPublicKey(path string) (*ecdsa.PublicKey, error) {
	data, err := readLimited(path, 4<<10)
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(data)
	if blk == nil || blk.Type != "PUBLIC KEY" {
		return nil, fmt.Errorf("%s is not a PEM public key", path)
	}
	k, err := x509.ParsePKIXPublicKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	pub, ok := k.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return nil, fmt.Errorf("%s is not a P-256 public key", path)
	}
	return pub, nil
}

// verifyAttestation checks an oracle JWS against the pinned oracle key and against the ledger: the
// signature and header (ES256, pinned kid), the issuer, the claims against the on-chain record, and
// that "<serial>.<sha256 of the JWS>" is exactly the reference the ledger holds.
func (c *cli) verifyAttestation(args []string) error {
	var kind, tender, bidder, jwsFile, pubFile string
	var milestone int
	var amount int64
	if err := c.subFlags("verify-attestation", args, func(fs *flag.FlagSet) {
		fs.StringVar(&kind, "kind", "guarantee", "")
		fs.StringVar(&tender, "tender", "", "")
		fs.StringVar(&bidder, "bidder", "", "")
		fs.IntVar(&milestone, "milestone", 0, "")
		fs.Int64Var(&amount, "amount", 0, "")
		fs.StringVar(&jwsFile, "jws", "", "")
		fs.StringVar(&pubFile, "pub", "", "")
	}); err != nil {
		return err
	}
	var iss, kid string
	switch kind {
	case "guarantee":
		iss, kid = jws.BankIssuer, jws.BankKid
		if bidder == "" {
			return usageError("verify-attestation --kind guarantee needs --bidder")
		}
	case "performance":
		iss, kid = jws.BankIssuer, jws.BankKid
	case "payment":
		iss, kid = jws.IBASIssuer, jws.IBASKid
		if milestone <= 0 {
			return usageError("verify-attestation --kind payment needs --milestone N")
		}
	default:
		return usageError(fmt.Sprintf("verify-attestation: unknown --kind %q (guarantee, performance or payment)", kind))
	}
	if tender == "" || jwsFile == "" || pubFile == "" {
		return usageError("verify-attestation needs --tender, --jws and --pub")
	}
	raw, err := readLimited(jwsFile, maxAttestationFile)
	if err != nil {
		return err
	}
	token := strings.TrimSpace(string(raw))
	pub, err := readECPublicKey(pubFile)
	if err != nil {
		return err
	}
	// Archive: the attestation expired minutes after it was issued; the audit is about who signed it and what it says.
	v := &jws.Verifier{Pub: pub, Kid: kid, Archive: true}
	var att jws.Attestation
	if err := v.Verify(token, &att); err != nil {
		return fmt.Errorf("attestation does not verify against the pinned %s key: %w", kid, err)
	}
	if att.Iss != iss {
		return fmt.Errorf("attestation issuer is %q, expected %q", att.Iss, iss)
	}
	if att.TenderID != tender {
		return fmt.Errorf("attestation is for tender %q, not %q", att.TenderID, tender)
	}
	l, err := c.d.connect(c.network, c.as)
	if err != nil {
		return err
	}
	defer l.Close()
	chainRef, err := checkAgainstLedger(l, kind, tender, bidder, milestone, amount, att)
	if err != nil {
		return err
	}
	if want := jws.ChainRef(att.Sub, token); chainRef != want {
		return fmt.Errorf("the ledger holds reference %q, but the JWS hashes to %q", chainRef, want)
	}
	fmt.Fprintf(c.out, "verified %s %s ref=%s\n", kind, att.Sub, chainRef)
	if kind == "performance" && amount == 0 {
		fmt.Fprintf(c.out, "note: the amount %d was not checked against the ledger (the ledger keeps none; it is only what the signed JWS says); pass --amount to compare\n", att.Amount)
	}
	return nil
}

func evalJSON(l ledger, v any, fn string, args ...string) error {
	res, err := l.Evaluate(fn, args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(res, v); err != nil {
		return fmt.Errorf("unexpected %s response: %w", fn, err)
	}
	return nil
}

// checkAgainstLedger compares the claims with the on-chain record and returns the on-chain reference.
func checkAgainstLedger(l ledger, kind, tender, bidder string, milestone int, amount int64, att jws.Attestation) (string, error) {
	switch kind {
	case "guarantee":
		var b struct {
			BidderID           string `json:"bidderID"`
			SecurityVerified   bool   `json:"securityVerified"`
			SecurityRef        string `json:"securityRef"`
			SecurityAmount     int64  `json:"securityAmount"`
			SecurityValidUntil int64  `json:"securityValidUntil"`
		}
		if err := evalJSON(l, &b, "GetBid", tender, bidder); err != nil {
			return "", err
		}
		switch {
		case !strings.HasPrefix(att.Sub, "BG-"):
			return "", fmt.Errorf("a guarantee attestation has a BG- serial, not %q", att.Sub)
		case !b.SecurityVerified || b.SecurityRef == "":
			return "", errors.New("the ledger holds no bid security for this bid")
		case att.BidderID != bidder:
			return "", fmt.Errorf("attestation is for bidder %q, not %q", att.BidderID, bidder)
		case att.Amount != b.SecurityAmount:
			return "", fmt.Errorf("attested amount %d differs from the ledger's %d", att.Amount, b.SecurityAmount)
		case att.ValidUntil != b.SecurityValidUntil:
			return "", fmt.Errorf("attested validUntil %d differs from the ledger's %d", att.ValidUntil, b.SecurityValidUntil)
		}
		return b.SecurityRef, nil
	case "performance":
		var t struct {
			Ref string `json:"performanceSecurityRef"`
		}
		if err := evalJSON(l, &t, "GetTender", tender); err != nil {
			return "", err
		}
		switch {
		case !strings.HasPrefix(att.Sub, "PS-"):
			return "", fmt.Errorf("a performance attestation has a PS- serial, not %q", att.Sub)
		case t.Ref == "":
			return "", errors.New("the ledger holds no performance security for this tender")
		case amount != 0 && att.Amount != amount: // the ledger keeps no amount, only the event does
			return "", fmt.Errorf("attested amount %d differs from --amount %d", att.Amount, amount)
		}
		return t.Ref, nil
	default: // payment
		var m struct {
			Status       string `json:"status"`
			EvidenceHash string `json:"evidenceHash"`
			PaymentRef   string `json:"paymentRef"`
			Amount       int64  `json:"amount"`
		}
		if err := evalJSON(l, &m, "GetMilestone", tender, strconv.Itoa(milestone)); err != nil {
			return "", err
		}
		switch {
		case att.Sub != fmt.Sprintf("IBAS-%s-%d", tender, milestone):
			return "", fmt.Errorf("attestation serial %q is not that of milestone %d", att.Sub, milestone)
		case m.Status != "PAID" || m.PaymentRef == "":
			return "", fmt.Errorf("milestone %d is %s on the ledger, not PAID", milestone, m.Status)
		case att.N != milestone:
			return "", fmt.Errorf("attestation is for milestone %d, not %d", att.N, milestone)
		case att.EvidenceHash != m.EvidenceHash:
			return "", errors.New("attested evidence hash differs from the ledger's")
		case att.Amount != m.Amount:
			return "", fmt.Errorf("attested amount %d differs from the ledger's %d", att.Amount, m.Amount)
		}
		return m.PaymentRef, nil
	}
}
