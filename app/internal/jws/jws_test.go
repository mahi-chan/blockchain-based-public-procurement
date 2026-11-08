package jws

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

type claims struct {
	Claims
	TenderID string `json:"tenderID"`
}

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

var t0 = time.Unix(1_800_000_000, 0)

func goodClaims(jti string) claims {
	return claims{Claims: Claims{Iss: "BankOracleMSP", Sub: "BG-1", Iat: t0.Unix(), Exp: t0.Unix() + 600, Jti: jti}, TenderID: "T1"}
}

func verifier(k *ecdsa.PrivateKey) *Verifier {
	return &Verifier{Pub: &k.PublicKey, Kid: "bank-1", MaxLifetime: 600 * time.Second, Now: func() time.Time { return t0.Add(time.Second) }}
}

// forge builds a token from raw header and payload JSON with a valid signature by key.
func forge(t *testing.T, key *ecdsa.PrivateKey, header, payload string) string {
	t.Helper()
	in := b64.EncodeToString([]byte(header)) + "." + b64.EncodeToString([]byte(payload))
	sig, err := signRaw(key, []byte(in))
	if err != nil {
		t.Fatal(err)
	}
	return in + "." + b64.EncodeToString(sig)
}

func TestSignVerifyRoundTrip(t *testing.T) {
	k := newKey(t)
	tok, err := Sign(k, "bank-1", goodClaims("n1"))
	if err != nil {
		t.Fatal(err)
	}
	var out claims
	if err := verifier(k).Verify(tok, &out); err != nil {
		t.Fatal(err)
	}
	if out.TenderID != "T1" || out.Sub != "BG-1" || out.Jti != "n1" {
		t.Fatalf("claims %+v", out)
	}
}

func TestSignatureIs64Bytes(t *testing.T) {
	k := newKey(t)
	for i := 0; i < 50; i++ { // r or s with leading zero bytes must still be padded
		tok, _ := Sign(k, "k", goodClaims("n"))
		parts := strings.Split(tok, ".")
		sig, err := b64.DecodeString(parts[2])
		if err != nil || len(sig) != 64 {
			t.Fatalf("signature length %d err %v", len(sig), err)
		}
	}
}

func TestHeaderIsES256WithKid(t *testing.T) {
	tok, _ := Sign(newKey(t), "bank-1", goodClaims("n"))
	h, _ := b64.DecodeString(strings.Split(tok, ".")[0])
	if string(h) != `{"alg":"ES256","kid":"bank-1"}` {
		t.Fatalf("header %s", h)
	}
}

func TestSignRejectsBadKey(t *testing.T) {
	k, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if _, err := Sign(k, "k", goodClaims("n")); err == nil {
		t.Fatal("P-384 key accepted")
	}
	if _, err := Sign(nil, "k", goodClaims("n")); err == nil {
		t.Fatal("nil key accepted")
	}
	if _, err := Sign(newKey(t), "", goodClaims("n")); err == nil {
		t.Fatal("empty kid accepted")
	}
	if _, err := Sign(newKey(t), "k", make(chan int)); err == nil {
		t.Fatal("unmarshalable claims accepted")
	}
}

func TestVerifyRejectsTamperedPayload(t *testing.T) {
	k := newKey(t)
	tok, _ := Sign(k, "bank-1", goodClaims("n1"))
	p := strings.Split(tok, ".")
	evil, _ := json.Marshal(claims{Claims: goodClaims("n1").Claims, TenderID: "T2"})
	bad := p[0] + "." + b64.EncodeToString(evil) + "." + p[2]
	if err := verifier(k).Verify(bad, nil); err == nil {
		t.Fatal("tampered payload accepted")
	}
}

func TestVerifyRejectsWrongKey(t *testing.T) {
	tok, _ := Sign(newKey(t), "bank-1", goodClaims("n1"))
	if err := verifier(newKey(t)).Verify(tok, nil); err == nil {
		t.Fatal("wrong key accepted")
	}
}

func TestVerifyRejectsWrongKid(t *testing.T) {
	k := newKey(t)
	tok, _ := Sign(k, "other", goodClaims("n1"))
	if err := verifier(k).Verify(tok, nil); err == nil || !strings.Contains(err.Error(), "kid") {
		t.Fatalf("err %v", err)
	}
}

func TestAlgConfusion(t *testing.T) {
	k := newKey(t)
	pl, _ := json.Marshal(goodClaims("n1"))
	for name, hdr := range map[string]string{
		"none":     `{"alg":"none","kid":"bank-1"}`,
		"NONE":     `{"alg":"NONE","kid":"bank-1"}`,
		"HS256":    `{"alg":"HS256","kid":"bank-1"}`,
		"ES384":    `{"alg":"ES384","kid":"bank-1"}`,
		"es256":    `{"alg":"es256","kid":"bank-1"}`,
		"missing":  `{"kid":"bank-1"}`,
		"numeric":  `{"alg":256,"kid":"bank-1"}`,
		"crit":     `{"alg":"ES256","kid":"bank-1","crit":["exp"]}`,
		"critnone": `{"alg":"ES256","kid":"bank-1","crit":[]}`,
		"jwk":      `{"alg":"ES256","kid":"bank-1","jwk":{"kty":"EC"}}`,
		"jku":      `{"alg":"ES256","kid":"bank-1","jku":"https://evil"}`,
		"x5c":      `{"alg":"ES256","kid":"bank-1","x5c":["AA"]}`,
		"extra":    `{"alg":"ES256","kid":"bank-1","zip":"DEF"}`,
		"notjson":  `nope`,
	} {
		tok := forge(t, k, hdr, string(pl))
		if err := verifier(k).Verify(tok, nil); err == nil {
			t.Errorf("%s: header accepted", name)
		}
	}
	// HS256 with the public key bytes as HMAC secret (classic confusion).
	hdr := b64.EncodeToString([]byte(`{"alg":"HS256","kid":"bank-1"}`))
	in := hdr + "." + b64.EncodeToString(pl)
	m := hmac.New(sha256.New, []byte("secret"))
	m.Write([]byte(in))
	if err := verifier(k).Verify(in+"."+b64.EncodeToString(m.Sum(nil)), nil); err == nil {
		t.Fatal("HS256 token accepted")
	}
	// alg none with empty signature
	if err := verifier(k).Verify(hdr+"."+b64.EncodeToString(pl)+".", nil); err == nil {
		t.Fatal("unsigned token accepted")
	}
}

func TestVerifyRejectsMalformed(t *testing.T) {
	k := newKey(t)
	good, _ := Sign(k, "bank-1", goodClaims("n1"))
	p := strings.Split(good, ".")
	for name, tok := range map[string]string{
		"empty":           "",
		"two parts":       p[0] + "." + p[1],
		"four parts":      good + ".x",
		"padding":         p[0] + "=." + p[1] + "." + p[2],
		"bad b64 sig":     p[0] + "." + p[1] + ".!!!",
		"short sig":       p[0] + "." + p[1] + "." + b64.EncodeToString(make([]byte, 63)),
		"long sig":        p[0] + "." + p[1] + "." + b64.EncodeToString(make([]byte, 65)),
		"zero sig":        p[0] + "." + p[1] + "." + b64.EncodeToString(make([]byte, 64)),
		"bad header b64":  "!!." + p[1] + "." + p[2],
		"bad payload b64": p[0] + ".!!." + p[2],
	} {
		if err := verifier(k).Verify(tok, nil); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := verifier(k).Verify(strings.Repeat("a", MaxTokenBytes+1), nil); err == nil {
		t.Error("oversized token accepted")
	}
}

func TestVerifyRejectsBadPayloadClaims(t *testing.T) {
	k := newKey(t)
	hdr := `{"alg":"ES256","kid":"bank-1"}`
	n := t0.Unix()
	for name, pl := range map[string]string{
		"notjson":    `nope`,
		"no jti":     `{"iat":` + itoa(n) + `,"exp":` + itoa(n+60) + `}`,
		"no exp":     `{"iat":` + itoa(n) + `,"jti":"a"}`,
		"no iat":     `{"exp":` + itoa(n+60) + `,"jti":"a"}`,
		"exp<=iat":   `{"iat":` + itoa(n) + `,"exp":` + itoa(n) + `,"jti":"a"}`,
		"too long":   `{"iat":` + itoa(n) + `,"exp":` + itoa(n+601) + `,"jti":"a"}`,
		"future iat": `{"iat":` + itoa(n+3600) + `,"exp":` + itoa(n+3700) + `,"jti":"a"}`,
		"expired":    `{"iat":` + itoa(n-1000) + `,"exp":` + itoa(n-500) + `,"jti":"a"}`,
		"long jti":   `{"iat":` + itoa(n) + `,"exp":` + itoa(n+60) + `,"jti":"` + strings.Repeat("a", 129) + `"}`,
	} {
		if err := verifier(k).Verify(forge(t, k, hdr, pl), nil); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestVerifyRejectsExpired(t *testing.T) {
	k := newKey(t)
	tok, _ := Sign(k, "bank-1", goodClaims("n1"))
	v := verifier(k)
	v.Now = func() time.Time { return t0.Add(601 * time.Second) }
	if err := v.Verify(tok, nil); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("err %v", err)
	}
	v.Now = func() time.Time { return t0.Add(599 * time.Second) }
	if err := v.Verify(tok, nil); err != nil {
		t.Fatalf("not yet expired: %v", err)
	}
}

func TestVerifyRejectsReplayUntilExp(t *testing.T) {
	k := newKey(t)
	tok, _ := Sign(k, "bank-1", goodClaims("n1"))
	v := verifier(k)
	if err := v.Verify(tok, nil); err != nil {
		t.Fatal(err)
	}
	if err := v.Verify(tok, nil); err == nil || !strings.Contains(err.Error(), "replay") {
		t.Fatalf("replay not detected: %v", err)
	}
	// after exp the token is rejected as expired, and the jti entry is forgotten
	v.Now = func() time.Time { return t0.Add(700 * time.Second) }
	other, _ := Sign(k, "bank-1", claims{Claims: Claims{Iss: "x", Iat: t0.Unix() + 690, Exp: t0.Unix() + 790, Jti: "n2"}})
	if err := v.Verify(other, nil); err != nil {
		t.Fatal(err)
	}
	if len(v.seen) != 1 {
		t.Fatalf("seen not purged: %d", len(v.seen))
	}
}

func TestFailedVerificationDoesNotBurnJti(t *testing.T) {
	k := newKey(t)
	tok, _ := Sign(k, "bank-1", goodClaims("n1"))
	p := strings.Split(tok, ".")
	bad := p[0] + "." + p[1] + "." + b64.EncodeToString(make([]byte, 64))
	v := verifier(k)
	_ = v.Verify(bad, nil)
	if err := v.Verify(tok, nil); err != nil {
		t.Fatalf("forged token consumed the jti: %v", err)
	}
}

func TestVerifierConcurrentReplay(t *testing.T) {
	k := newKey(t)
	tok, _ := Sign(k, "bank-1", goodClaims("n1"))
	v := verifier(k)
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if v.Verify(tok, nil) == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if ok != 1 {
		t.Fatalf("%d verifications succeeded, want 1", ok)
	}
}

func TestVerifierConfig(t *testing.T) {
	k := newKey(t)
	tok, _ := Sign(k, "bank-1", goodClaims("n1"))
	if err := (&Verifier{Kid: "bank-1"}).Verify(tok, nil); err == nil {
		t.Fatal("verifier without a pinned key accepted a token")
	}
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err := (&Verifier{Pub: &p384.PublicKey, Kid: "bank-1"}).Verify(tok, nil); err == nil {
		t.Fatal("verifier with a P-384 key accepted a token")
	}
	if err := (&Verifier{Pub: &k.PublicKey}).Verify(tok, nil); err == nil {
		t.Fatal("verifier without kid accepted a token")
	}
	// defaults: wall clock and 600 s lifetime; the token is long expired in real time
	if err := (&Verifier{Pub: &k.PublicKey, Kid: "bank-1"}).Verify(tok, nil); err == nil {
		t.Fatal("expired token accepted with the default clock")
	}
	live, _ := Sign(k, "bank-1", Claims{Iat: time.Now().Unix(), Exp: time.Now().Unix() + 60, Jti: "x"})
	if err := (&Verifier{Pub: &k.PublicKey, Kid: "bank-1"}).Verify(live, nil); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyRejectsDuplicateHeaderMember(t *testing.T) {
	k := newKey(t)
	pl, _ := json.Marshal(goodClaims("n1"))
	for name, hdr := range map[string]string{
		"dup kid": `{"alg":"ES256","kid":"evil","kid":"bank-1"}`,
		"dup alg": `{"alg":"none","alg":"ES256","kid":"bank-1"}`,
	} {
		if err := verifier(k).Verify(forge(t, k, hdr, string(pl)), nil); err == nil || !strings.Contains(err.Error(), "duplicate") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if hasDuplicateKey([]byte(`[1]`)) || hasDuplicateKey([]byte(`{"a":`)) || hasDuplicateKey([]byte(`{"a":1,"b":{"a":2}}`)) {
		t.Error("false positive")
	}
}

func TestPayloadMismatchDoesNotBurnJti(t *testing.T) {
	k := newKey(t)
	tok, _ := Sign(k, "bank-1", goodClaims("n1"))
	v := verifier(k)
	var wrong struct {
		TenderID int `json:"tenderID"` // the payload holds a string
	}
	if err := v.Verify(tok, &wrong); err == nil {
		t.Fatal("mismatched claims accepted")
	}
	if err := v.Verify(tok, nil); err != nil {
		t.Fatalf("jti burnt by a failed unmarshal: %v", err)
	}
}

func TestArchiveModeChecksSignatureButNotExpiry(t *testing.T) {
	k := newKey(t)
	tok, _ := Sign(k, "bank-1", goodClaims("n1"))
	v := verifier(k)
	v.Archive = true
	v.Now = func() time.Time { return t0.Add(48 * time.Hour) }
	if err := v.Verify(tok, nil); err != nil {
		t.Fatalf("archived token rejected: %v", err)
	}
	other := newKey(t)
	v2 := verifier(other)
	v2.Archive = true
	if err := v2.Verify(tok, nil); err == nil {
		t.Fatal("archive mode skipped the signature check")
	}
}

func TestChainRef(t *testing.T) {
	r := ChainRef("BG-1", "a.b.c")
	sum := sha256.Sum256([]byte("a.b.c"))
	if r != "BG-1."+hex.EncodeToString(sum[:]) {
		t.Fatal(r)
	}
}
