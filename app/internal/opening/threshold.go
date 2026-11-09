// Package opening implements the 3-of-5 threshold opening of sealed bids
// (report section 4.4): a tender opening key on the Ed25519 group, Shamir-split
// by a dealer, used through partial decryptions so that the private key is never
// reassembled.
//
// Bid packages are hybrid ElGamal: with the opening key x and P = xG, a package
// carries K = rG and is encrypted under a key derived from S = rP. Holder i
// computes D_i = x_i*K; any t of the D_i give S = x*K by Lagrange interpolation
// in the exponent.
//
// Limits (documented, not hidden):
//   - A dealer sees the whole key x while it runs Generate. The report's DKG
//     (Pedersen) removes that; here the dealer must discard x (Generate never
//     returns it), run on a machine of a neutral organisation (not the procuring
//     entity) and shred its copies of the shares after hand-out.
//   - No organisation may hold t-1 or more shares (checkComposition): the procuring
//     entity plus one ally must still be short of the threshold.
//   - Partials carry no proof of correct decryption. A malicious holder can
//     submit a wrong D_i; Combine then yields a wrong S and the AES-GCM tag of the
//     package rejects it, so garbage plaintext is never returned, but the faulty
//     holder is not identified by this library.
//   - Group elements received from outside (K, D_i, P) are checked to be in the
//     prime-order subgroup and not the identity.
package opening

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strings"

	"filippo.io/edwards25519"

	"pcbd/internal/fabric"
)

// PublicKey is the public part of a tender opening key. Holders[i] is the holder
// of the share with Index i, so Combine can bind a partial to its holder.
type PublicKey struct {
	TenderID  string   `json:"tenderID"`
	Threshold int      `json:"threshold"`
	N         int      `json:"n"`
	Pub       string   `json:"pub"` // hex, compressed Ed25519 point P = xG
	Holders   []string `json:"holders"`
}

// Share is one holder's secret share of the opening key. Index is 0-based; the
// share is the polynomial value at Index+1 (position 0 is the key itself).
type Share struct {
	TenderID string `json:"tenderID"`
	Holder   string `json:"holder"`
	Index    int    `json:"index"`
	Scalar   string `json:"scalar"` // hex, 32 bytes; secret
}

// String keeps the share scalar out of logs.
func (s Share) String() string {
	return fmt.Sprintf("Share{tender=%s holder=%s index=%d}", s.TenderID, s.Holder, s.Index)
}

// Partial is a holder's partial decryption D = share*K of one package.
type Partial struct {
	TenderID string `json:"tenderID"`
	Holder   string `json:"holder"`
	Index    int    `json:"index"`
	D        string `json:"d"` // hex, compressed point
}

// groupOrder is the order l of the prime-order subgroup of Ed25519.
var groupOrder = func() *big.Int {
	l, _ := new(big.Int).SetString("27742317777372353535851937790883648493", 10)
	return l.Add(l, new(big.Int).Lsh(big.NewInt(1), 252))
}()

func randomScalar() (*edwards25519.Scalar, error) {
	var b [64]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	return edwards25519.NewScalar().SetUniformBytes(b[:])
}

// smallScalar returns the scalar for a small non-negative integer.
func smallScalar(v int) *edwards25519.Scalar {
	if v < 0 || v > math.MaxUint16 {
		panic(fmt.Sprintf("opening: small scalar %d out of range", v))
	}
	var b [32]byte
	binary.LittleEndian.PutUint16(b[:2], uint16(v))
	s, err := edwards25519.NewScalar().SetCanonicalBytes(b[:])
	if err != nil { // unreachable: v is far below the group order
		panic(err)
	}
	return s
}

func bigToScalar(v *big.Int) (*edwards25519.Scalar, error) {
	var b [32]byte
	be := v.FillBytes(b[:]) // big endian
	for i, j := 0, len(be)-1; i < j; i, j = i+1, j-1 {
		be[i], be[j] = be[j], be[i]
	}
	return edwards25519.NewScalar().SetCanonicalBytes(be)
}

// parsePoint decodes a hex point and requires it to be a non-identity element of
// the prime-order subgroup.
func parsePoint(h string) (*edwards25519.Point, error) {
	b, err := hex.DecodeString(h)
	if err != nil {
		return nil, fmt.Errorf("point is not hex: %w", err)
	}
	return ParsePoint(b)
}

// ParsePoint validates a 32-byte encoded point: canonical, not the identity, in the
// prime-order subgroup.
func ParsePoint(b []byte) (*edwards25519.Point, error) {
	if len(b) != 32 {
		return nil, fmt.Errorf("point must be 32 bytes, got %d", len(b))
	}
	p, err := new(edwards25519.Point).SetBytes(b)
	if err != nil {
		return nil, fmt.Errorf("invalid point: %w", err)
	}
	if !bytes.Equal(p.Bytes(), b) {
		return nil, errors.New("invalid point: non-canonical encoding")
	}
	if p.Equal(edwards25519.NewIdentityPoint()) == 1 {
		return nil, errors.New("invalid point: identity")
	}
	// (l-1)*P + P = l*P is the identity exactly when P has no torsion component.
	negOne := edwards25519.NewScalar().Negate(smallScalar(1))
	q := new(edwards25519.Point).ScalarMult(negOne, p)
	q.Add(q, p)
	if q.Equal(edwards25519.NewIdentityPoint()) != 1 {
		return nil, errors.New("invalid point: not in the prime-order subgroup")
	}
	return p, nil
}

var holderRe = regexp.MustCompile(`^([a-z]+)/([a-z0-9][a-z0-9._-]*)$`)

// ValidateHolder accepts only the canonical form org/user: lowercase, no
// whitespace, org one of the consortium organisations. Aliases such as
// "LGED/toc1" or "lged /toc1" are refused so that the per-organisation limit
// of checkComposition cannot be dodged by spelling.
func ValidateHolder(h string) error {
	m := holderRe.FindStringSubmatch(h)
	if m == nil {
		return fmt.Errorf("holder %q must look like org/user in lowercase, e.g. lged/toc1", h)
	}
	if _, ok := fabric.Orgs[m[1]]; !ok {
		return fmt.Errorf("holder %q: unknown organisation %q", h, m[1])
	}
	return nil
}

// CanonicalBytes is the exact byte form of public.json: indented JSON of the
// struct in field order. keygen writes these bytes and prints their SHA-256;
// KeyHash recomputes it from any parsed key, so the hash does not depend on how
// the key was transported (file, or embedded in the tender document).
func CanonicalBytes(pub PublicKey) ([]byte, error) { return json.MarshalIndent(pub, "", "  ") }

// KeyHash is the lowercase hex SHA-256 of CanonicalBytes: the value registered
// on chain by RegisterOpeningKey.
func KeyHash(pub PublicKey) (string, error) {
	b, err := CanonicalBytes(pub)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// MaxHolders bounds the number of shares (and so the share index in files).
const MaxHolders = 64

// orgOf is the organisation part of an "org/user" holder name (the whole name if there is no slash).
func orgOf(holder string) string {
	org, _, _ := strings.Cut(holder, "/")
	return org
}

// checkComposition refuses a holder set in which one organisation alone holds
// t-1 or more shares: that organisation plus any single ally could open every
// bid without the rest (report section 4.4 requires that the procuring entity
// cannot). It follows that t must be at least 3.
func checkComposition(holders []string, t int) error {
	per := map[string]int{}
	for _, h := range holders {
		per[orgOf(h)]++
	}
	for org, n := range per {
		if n >= t-1 {
			return fmt.Errorf("organisation %q holds %d of the shares; with threshold %d no organisation may hold %d or more (it and one ally could open bids); spread the holders or raise the threshold", org, n, t, t-1)
		}
	}
	return nil
}

func checkPublicKey(pub PublicKey) error {
	if pub.Threshold < 2 || pub.Threshold > pub.N {
		return fmt.Errorf("invalid public key: threshold %d with %d holders", pub.Threshold, pub.N)
	}
	if len(pub.Holders) != pub.N {
		return fmt.Errorf("invalid public key: %d holders listed for n=%d", len(pub.Holders), pub.N)
	}
	for _, h := range pub.Holders {
		if err := ValidateHolder(h); err != nil {
			return fmt.Errorf("invalid public key: %w", err)
		}
	}
	return checkComposition(pub.Holders, pub.Threshold)
}

// Generate creates a tender opening key and Shamir-splits it t-of-len(holders).
// The private key is not returned and not kept; only the shares carry it.
func Generate(tenderID string, holders []string, t int) (PublicKey, []Share, error) {
	n := len(holders)
	if tenderID == "" {
		return PublicKey{}, nil, errors.New("tender ID is required")
	}
	if t <= 1 || t > n {
		return PublicKey{}, nil, fmt.Errorf("threshold must satisfy 1 < t <= %d holders, got %d", n, t)
	}
	if n > MaxHolders {
		return PublicKey{}, nil, fmt.Errorf("at most %d holders", MaxHolders)
	}
	seen := map[string]bool{}
	for _, h := range holders {
		if err := ValidateHolder(h); err != nil {
			return PublicKey{}, nil, err
		}
		if seen[h] {
			return PublicKey{}, nil, fmt.Errorf("duplicate holder %q", h)
		}
		seen[h] = true
	}
	if err := checkComposition(holders, t); err != nil {
		return PublicKey{}, nil, err
	}
	coef := make([]*edwards25519.Scalar, t) // coef[0] is the key x
	for i := range coef {
		c, err := randomScalar()
		if err != nil {
			return PublicKey{}, nil, err
		}
		coef[i] = c
	}
	pub := PublicKey{TenderID: tenderID, Threshold: t, N: n, Holders: append([]string(nil), holders...),
		Pub: hex.EncodeToString(new(edwards25519.Point).ScalarBaseMult(coef[0]).Bytes())}
	shares := make([]Share, n)
	for i := range shares {
		x := smallScalar(i + 1)
		acc := edwards25519.NewScalar().Set(coef[t-1]) // Horner's rule
		for j := t - 2; j >= 0; j-- {
			acc.MultiplyAdd(acc, x, coef[j])
		}
		shares[i] = Share{TenderID: tenderID, Holder: holders[i], Index: i, Scalar: hex.EncodeToString(acc.Bytes())}
	}
	return pub, shares, nil
}

// PartialDecrypt computes D = share*K for the package point K (32 bytes).
func PartialDecrypt(s Share, k []byte) (Partial, error) {
	kp, err := ParsePoint(k)
	if err != nil {
		return Partial{}, fmt.Errorf("package point K: %w", err)
	}
	raw, err := hex.DecodeString(s.Scalar)
	if err != nil {
		return Partial{}, fmt.Errorf("share scalar is not hex: %w", err)
	}
	sc, err := edwards25519.NewScalar().SetCanonicalBytes(raw)
	if err != nil {
		return Partial{}, fmt.Errorf("share scalar is invalid: %w", err)
	}
	d := new(edwards25519.Point).ScalarMult(sc, kp)
	return Partial{TenderID: s.TenderID, Holder: s.Holder, Index: s.Index, D: hex.EncodeToString(d.Bytes())}, nil
}

// checkPartials applies the structural rules shared by Combine and CombineVerified.
func checkPartials(pub PublicKey, k []byte, parts []Partial) error {
	if err := checkPublicKey(pub); err != nil {
		return err
	}
	if _, err := ParsePoint(k); err != nil {
		return fmt.Errorf("package point K: %w", err)
	}
	idx := map[int]bool{}
	hold := map[string]bool{}
	for _, p := range parts {
		switch {
		case ValidateHolder(p.Holder) != nil:
			return ValidateHolder(p.Holder)
		case p.TenderID != pub.TenderID:
			return fmt.Errorf("partial of holder %q is for tender %q, not %q", p.Holder, p.TenderID, pub.TenderID)
		case p.Index < 0 || p.Index >= pub.N:
			return fmt.Errorf("partial index %d out of range 0..%d", p.Index, pub.N-1)
		case idx[p.Index]:
			return fmt.Errorf("duplicate partial index %d: two partials from the same share count once", p.Index)
		case hold[p.Holder]:
			return fmt.Errorf("duplicate holder %q", p.Holder)
		case pub.Holders[p.Index] != p.Holder:
			return fmt.Errorf("index %d belongs to holder %q, not %q", p.Index, pub.Holders[p.Index], p.Holder)
		}
		idx[p.Index], hold[p.Holder] = true, true
	}
	if len(parts) < pub.Threshold {
		return fmt.Errorf("need %d distinct partials, got %d", pub.Threshold, len(parts))
	}
	return nil
}

// Combine interpolates S = x*K from the first pub.Threshold partials of distinct
// holders. It refuses too few partials, a repeated index or holder, a holder that
// does not own the claimed index, and partials of another tender. It cannot tell
// whether S is right; see CombineVerified.
func Combine(pub PublicKey, k []byte, parts []Partial) ([]byte, error) {
	if err := checkPartials(pub, k, parts); err != nil {
		return nil, err
	}
	return interpolate(parts[:pub.Threshold])
}

// maxSubsets bounds the t-subsets CombineVerified tries (at most 64 holders, so
// C(n,t) could otherwise explode).
const maxSubsets = 1000

// CombineVerified is Combine for callers that can test S (opens reports whether
// S decrypts the package). With more than t partials it tries t-subsets until
// opens accepts one and returns the holders whose partials are wrong (a partial
// outside the working subset that does not fit it); correct surplus partials are
// not reported. With exactly t partials a failure cannot be attributed.
func CombineVerified(pub PublicKey, k []byte, parts []Partial, opens func(s []byte) bool) (s []byte, bad []string, err error) {
	if err := checkPartials(pub, k, parts); err != nil {
		return nil, nil, err
	}
	t := pub.Threshold
	// try returns S if the subset opens the package; a malformed D point just means "does not open",
	// so one holder sending garbage cannot stop the others from opening.
	try := func(use []Partial) []byte {
		s, err := interpolate(use)
		if err != nil || !opens(s) {
			return nil
		}
		return s
	}
	pick := make([]int, t)
	for i := range pick {
		pick[i] = i
	}
	n := len(parts)
	for tries := 0; tries < maxSubsets; tries++ {
		use := make([]Partial, t)
		in := map[int]bool{}
		for i, j := range pick {
			use[i], in[j] = parts[j], true
		}
		if s := try(use); s != nil {
			for j, p := range parts {
				if in[j] {
					continue
				}
				// p is right iff swapping it for one member of a working subset still opens
				swapped := append([]Partial{p}, use[1:]...)
				if try(swapped) == nil {
					bad = append(bad, p.Holder)
				}
			}
			return s, bad, nil
		}
		// next combination in lexicographic order
		i := t - 1
		for i >= 0 && pick[i] == n-t+i {
			i--
		}
		if i < 0 {
			break
		}
		pick[i]++
		for j := i + 1; j < t; j++ {
			pick[j] = pick[j-1] + 1
		}
	}
	if n == t {
		return nil, nil, errors.New("the partials do not open the package: at least one is wrong (with exactly the threshold number of partials it cannot be told which)")
	}
	return nil, nil, fmt.Errorf("no %d of the %d partials open the package: too many wrong partials (or more than %d combinations)", t, n, maxSubsets)
}

// interpolate is Lagrange interpolation at 0 in the exponent over the given partials.
func interpolate(use []Partial) ([]byte, error) {
	sum := edwards25519.NewIdentityPoint()
	for j, pj := range use {
		d, err := parsePoint(pj.D)
		if err != nil {
			return nil, fmt.Errorf("partial of %q: %w", pj.Holder, err)
		}
		// Lagrange coefficient at 0: prod over m != j of x_m / (x_m - x_j), mod l.
		num, den := big.NewInt(1), big.NewInt(1)
		xj := big.NewInt(int64(pj.Index + 1))
		for m, pm := range use {
			if m == j {
				continue
			}
			xm := big.NewInt(int64(pm.Index + 1))
			num.Mul(num, xm).Mod(num, groupOrder)
			den.Mul(den, new(big.Int).Sub(xm, xj)).Mod(den, groupOrder)
		}
		lam, err := bigToScalar(num.Mul(num, den.ModInverse(den, groupOrder)).Mod(num, groupOrder))
		if err != nil {
			return nil, err
		}
		sum.Add(sum, new(edwards25519.Point).ScalarMult(lam, d))
	}
	return sum.Bytes(), nil
}

func decodeStrict(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("unexpected data after the JSON value")
	}
	return nil
}

// ParsePublicKey reads and validates a public.json.
func ParsePublicKey(b []byte) (PublicKey, error) {
	var p PublicKey
	if err := decodeStrict(b, &p); err != nil {
		return p, fmt.Errorf("opening public key: %w", err)
	}
	if err := checkPublicKey(p); err != nil {
		return p, err
	}
	if _, err := parsePoint(p.Pub); err != nil {
		return p, fmt.Errorf("opening public key: %w", err)
	}
	return p, nil
}

// ParseShare reads and validates a share file.
func ParseShare(b []byte) (Share, error) {
	var s Share
	if err := decodeStrict(b, &s); err != nil {
		return s, fmt.Errorf("share file: %w", err)
	}
	raw, err := hex.DecodeString(s.Scalar)
	if err == nil {
		_, err = edwards25519.NewScalar().SetCanonicalBytes(raw)
	}
	if err != nil || s.TenderID == "" || s.Holder == "" || s.Index < 0 || s.Index >= MaxHolders {
		return Share{}, errors.New("share file: not a valid opening-key share")
	}
	return s, nil
}

// ParsePartial reads and validates a partial decryption.
func ParsePartial(b []byte) (Partial, error) {
	var p Partial
	if err := decodeStrict(b, &p); err != nil {
		return p, fmt.Errorf("partial file: %w", err)
	}
	if _, err := parsePoint(p.D); err != nil {
		return Partial{}, fmt.Errorf("partial file: %w", err)
	}
	return p, nil
}
