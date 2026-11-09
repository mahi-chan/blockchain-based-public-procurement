// Package jws implements the one JWS profile the oracle attestations use:
// compact serialization, ES256 only (RFC 7515 / RFC 7518 section 3.4) with the
// raw 64-byte r||s signature, standard library only.
//
// The verifier is deliberately narrow: the public key is pinned by the caller
// (never taken from the token), the header must be exactly {alg: ES256, kid,
// optional typ}, a token must carry a short-lived iat/exp window and a jti, and
// a jti is accepted once until its token has expired.
package jws

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"
)

const (
	// MaxTokenBytes bounds what Verify will parse.
	MaxTokenBytes = 8 << 10
	// MaxJtiBytes bounds the nonce length.
	MaxJtiBytes = 128
	// DefaultMaxLifetime is the largest accepted exp-iat.
	DefaultMaxLifetime = 600 * time.Second
	// clockSkew is how far in the future an iat may lie.
	clockSkew = 30 * time.Second
	sigLen    = 64
)

var b64 = base64.RawURLEncoding

// Claims are the registered claims every attestation carries; embed it in the
// payload struct. Iat, Exp (unix seconds) and Jti are mandatory.
type Claims struct {
	Iss string `json:"iss,omitempty"`
	Sub string `json:"sub,omitempty"`
	Iat int64  `json:"iat"`
	Exp int64  `json:"exp"`
	Jti string `json:"jti"`
}

// NewJti returns a random 128-bit nonce as hex.
func NewJti() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", b[:]), nil
}

func checkKey(pub *ecdsa.PublicKey) error {
	if pub == nil || pub.Curve != elliptic.P256() {
		return errors.New("jws: ES256 needs a P-256 key")
	}
	return nil
}

// signRaw returns the fixed-length r||s signature over SHA-256(input).
func signRaw(key *ecdsa.PrivateKey, input []byte) ([]byte, error) {
	if key == nil {
		return nil, errors.New("jws: nil key")
	}
	if err := checkKey(&key.PublicKey); err != nil {
		return nil, err
	}
	h := sha256.Sum256(input)
	der, err := ecdsa.SignASN1(rand.Reader, key, h[:])
	if err != nil {
		return nil, err
	}
	var sig struct{ R, S *big.Int }
	if _, err := asn1.Unmarshal(der, &sig); err != nil {
		return nil, err
	}
	out := make([]byte, sigLen)
	sig.R.FillBytes(out[:32])
	sig.S.FillBytes(out[32:])
	return out, nil
}

func verifyRaw(pub *ecdsa.PublicKey, input, sig []byte) bool {
	if len(sig) != sigLen {
		return false
	}
	der, err := asn1.Marshal(struct{ R, S *big.Int }{new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])})
	if err != nil {
		return false
	}
	h := sha256.Sum256(input)
	return ecdsa.VerifyASN1(pub, h[:], der)
}

// Sign returns the compact JWS of claims with header {"alg":"ES256","kid":kid}.
func Sign(key *ecdsa.PrivateKey, kid string, claims any) (string, error) {
	if kid == "" {
		return "", errors.New("jws: kid is required")
	}
	hdr, err := json.Marshal(map[string]string{"alg": "ES256", "kid": kid}) // sorted keys: alg, kid
	if err != nil {
		return "", err
	}
	pl, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	in := b64.EncodeToString(hdr) + "." + b64.EncodeToString(pl)
	sig, err := signRaw(key, []byte(in))
	if err != nil {
		return "", err
	}
	return in + "." + b64.EncodeToString(sig), nil
}

// Verifier checks tokens against one pinned key. It is safe for concurrent use.
type Verifier struct {
	Pub         *ecdsa.PublicKey // the oracle's pinned public key
	Kid         string           // the only accepted kid
	MaxLifetime time.Duration    // largest exp-iat; zero means DefaultMaxLifetime
	Now         func() time.Time // nil means time.Now
	// Archive is for auditing a stored attestation long after it expired: the signature, header,
	// claims and window length are still checked, but not that the token is unexpired or not issued in the future.
	Archive bool

	mu   sync.Mutex
	seen map[string]int64 // jti -> exp
}

// allowed header members; anything else (crit, jwk, jku, x5c, zip, ...) is refused.
var allowedHeader = map[string]bool{"alg": true, "kid": true, "typ": true}

// Verify checks the token and, when out is not nil, unmarshals the payload into it.
// It rejects a bad signature, any header other than ES256 with the pinned kid,
// an expired or over-long or missing validity window, and a replayed jti.
func (v *Verifier) Verify(token string, out any) error {
	if err := checkKey(v.Pub); err != nil {
		return err
	}
	if v.Kid == "" {
		return errors.New("jws: verifier has no pinned kid")
	}
	if len(token) > MaxTokenBytes {
		return errors.New("jws: token too large")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return errors.New("jws: not a compact JWS")
	}
	rawHdr, err := b64.Strict().DecodeString(parts[0])
	if err != nil {
		return errors.New("jws: bad header encoding")
	}
	rawPl, err := b64.Strict().DecodeString(parts[1])
	if err != nil {
		return errors.New("jws: bad payload encoding")
	}
	sig, err := b64.Strict().DecodeString(parts[2])
	if err != nil {
		return errors.New("jws: bad signature encoding")
	}
	var hdr map[string]json.RawMessage
	if err := json.Unmarshal(rawHdr, &hdr); err != nil {
		return errors.New("jws: bad header")
	}
	if hasDuplicateKey(rawHdr) {
		return errors.New("jws: duplicate header member")
	}
	for k := range hdr {
		if !allowedHeader[k] {
			return fmt.Errorf("jws: unsupported header %q", k)
		}
	}
	var alg, kid string
	if json.Unmarshal(hdr["alg"], &alg) != nil || alg != "ES256" {
		return errors.New("jws: alg must be ES256")
	}
	if json.Unmarshal(hdr["kid"], &kid) != nil || kid != v.Kid {
		return errors.New("jws: unexpected kid")
	}
	if !verifyRaw(v.Pub, []byte(parts[0]+"."+parts[1]), sig) {
		return errors.New("jws: bad signature")
	}
	var c Claims
	if err := json.Unmarshal(rawPl, &c); err != nil {
		return errors.New("jws: bad payload")
	}
	if err := v.checkWindow(c); err != nil {
		return err
	}
	if out != nil {
		if err := json.Unmarshal(rawPl, out); err != nil {
			return errors.New("jws: payload does not match the expected claims")
		}
	}
	// Last, so that a token that fails any other check never uses up its jti.
	return v.remember(c)
}

// hasDuplicateKey reports whether the top-level JSON object repeats a member name
// (encoding/json would silently keep the last one).
func hasDuplicateKey(raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return false
		}
		k, _ := kt.(string)
		if seen[k] {
			return true
		}
		seen[k] = true
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return false
		}
	}
	return false
}

func (v *Verifier) now() time.Time {
	if v.Now != nil {
		return v.Now()
	}
	return time.Now()
}

func (v *Verifier) checkWindow(c Claims) error {
	max := v.MaxLifetime
	if max <= 0 {
		max = DefaultMaxLifetime
	}
	if c.Jti == "" || len(c.Jti) > MaxJtiBytes {
		return errors.New("jws: jti is required (1-128 bytes)")
	}
	if c.Iat <= 0 || c.Exp <= 0 {
		return errors.New("jws: iat and exp are required")
	}
	if c.Exp <= c.Iat || time.Duration(c.Exp-c.Iat)*time.Second > max {
		return errors.New("jws: validity window is empty or longer than allowed")
	}
	if v.Archive {
		return nil
	}
	now := v.now().Unix()
	if c.Iat > now+int64(clockSkew/time.Second) {
		return errors.New("jws: issued in the future")
	}
	if now >= c.Exp {
		return errors.New("jws: token expired")
	}
	return nil
}

// remember records the jti until exp; a second sighting is a replay. Entries of
// expired tokens are dropped here, so the map is bounded by the tokens in flight.
func (v *Verifier) remember(c Claims) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.seen == nil {
		v.seen = map[string]int64{}
	}
	now := v.now().Unix()
	for j, exp := range v.seen {
		if now >= exp {
			delete(v.seen, j)
		}
	}
	if _, dup := v.seen[c.Jti]; dup {
		return errors.New("jws: replay: jti already used")
	}
	v.seen[c.Jti] = c.Exp
	return nil
}
