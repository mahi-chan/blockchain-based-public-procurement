package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pcbd/internal/jws"
)

type attFixture struct {
	h        *harness
	key      *ecdsa.PrivateKey
	pubFile  string
	jwsFile  string
	token    string
	chainRef string
	dir      string
}

func writePubPEM(t *testing.T, dir string, pub *ecdsa.PublicKey) string {
	der, _ := x509.MarshalPKIXPublicKey(pub)
	p := filepath.Join(dir, "pub.pem")
	if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func newAttFixture(t *testing.T, att jws.Attestation, kid string) *attFixture {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	att.Iat, att.Exp, att.Jti = 1000, 1600, "j1" // long expired: the audit must still accept it
	tok, err := jws.Sign(key, kid, att)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	f := &attFixture{h: newHarness(t), key: key, token: tok, dir: dir, chainRef: jws.ChainRef(att.Sub, tok)}
	f.pubFile = writePubPEM(t, dir, &key.PublicKey)
	f.jwsFile = filepath.Join(dir, "a.jws")
	os.WriteFile(f.jwsFile, []byte(tok+"\n"), 0o600)
	return f
}

func (f *attFixture) run(args ...string) (int, string, string) {
	return f.h.run(append([]string{"--as", "civil/public", "verify-attestation", "--jws", f.jwsFile, "--pub", f.pubFile}, args...)...)
}

func guaranteeFixture(t *testing.T) *attFixture {
	f := newAttFixture(t, jws.Attestation{Claims: jws.Claims{Iss: jws.BankIssuer, Sub: "BG-1"}, TenderID: "DEMO-A", BidderID: "B001", Amount: 10000, ValidUntil: 1900000000}, jws.BankKid)
	f.h.ledger.results["GetBid"] = fmt.Sprintf(`{"bidderID":"B001","securityVerified":true,"securityRef":%q,"securityAmount":10000,"securityValidUntil":1900000000}`, f.chainRef)
	return f
}

func TestVerifyAttestationGuarantee(t *testing.T) {
	f := guaranteeFixture(t)
	code, out, e := f.run("--tender", "DEMO-A", "--bidder", "B001")
	if code != 0 || out != "verified guarantee BG-1 ref="+f.chainRef+"\n" {
		t.Fatalf("code %d out %q err %q", code, out, e)
	}
}

func TestVerifyAttestationRejectsTamperedJWS(t *testing.T) {
	f := guaranteeFixture(t)
	p := strings.Split(f.token, ".")
	evil := p[0] + "." + b64(`{"iss":"BankOracleMSP","sub":"BG-1","iat":1000,"exp":1600,"jti":"j1","tenderID":"DEMO-A","bidderID":"B001","amount":99999999,"validUntil":1900000000}`) + "." + p[2]
	os.WriteFile(f.jwsFile, []byte(evil), 0o600)
	code, _, e := f.run("--tender", "DEMO-A", "--bidder", "B001")
	if code != 1 || !strings.Contains(e, "bad signature") {
		t.Fatalf("code %d err %q", code, e)
	}
}

func TestVerifyAttestationRejectsWrongKeyAndKid(t *testing.T) {
	f := guaranteeFixture(t)
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	f.pubFile = writePubPEM(t, t.TempDir(), &other.PublicKey)
	if code, _, e := f.run("--tender", "DEMO-A", "--bidder", "B001"); code != 1 || !strings.Contains(e, "does not verify") {
		t.Fatalf("wrong key: %d %q", code, e)
	}
	// signed with the IBAS kid but checked as a bank guarantee
	g := newAttFixture(t, jws.Attestation{Claims: jws.Claims{Iss: jws.BankIssuer, Sub: "BG-1"}, TenderID: "DEMO-A", BidderID: "B001"}, jws.IBASKid)
	if code, _, e := g.run("--tender", "DEMO-A", "--bidder", "B001"); code != 1 || !strings.Contains(e, "kid") {
		t.Fatalf("wrong kid: %d %q", code, e)
	}
}

func TestVerifyAttestationRejectsMismatches(t *testing.T) {
	cases := map[string]struct {
		mutate func(f *attFixture)
		args   []string
		want   string
	}{
		"other ref on chain": {func(f *attFixture) {
			f.h.ledger.results["GetBid"] = strings.Replace(f.h.ledger.results["GetBid"], f.chainRef, "BG-1."+strings.Repeat("0", 64), 1)
		}, []string{"--tender", "DEMO-A", "--bidder", "B001"}, "hashes to"},
		"other tender": {func(*attFixture) {}, []string{"--tender", "OTHER", "--bidder", "B001"}, "not \"OTHER\""},
		"other bidder": {func(*attFixture) {}, []string{"--tender", "DEMO-A", "--bidder", "B002"}, "bidder"},
		"amount differs": {func(f *attFixture) {
			f.h.ledger.results["GetBid"] = strings.Replace(f.h.ledger.results["GetBid"], `"securityAmount":10000`, `"securityAmount":5`, 1)
		}, []string{"--tender", "DEMO-A", "--bidder", "B001"}, "amount"},
		"validUntil differs": {func(f *attFixture) {
			f.h.ledger.results["GetBid"] = strings.Replace(f.h.ledger.results["GetBid"], `"securityValidUntil":1900000000`, `"securityValidUntil":1`, 1)
		}, []string{"--tender", "DEMO-A", "--bidder", "B001"}, "validUntil"},
		"no security on chain": {func(f *attFixture) {
			f.h.ledger.results["GetBid"] = `{"securityVerified":false,"securityRef":""}`
		}, []string{"--tender", "DEMO-A", "--bidder", "B001"}, "no bid security"},
		"bad ledger json": {func(f *attFixture) { f.h.ledger.results["GetBid"] = "junk" }, []string{"--tender", "DEMO-A", "--bidder", "B001"}, "unexpected GetBid"},
		"ledger error":    {func(f *attFixture) { f.h.ledger.errs["GetBid"] = fmt.Errorf("peer down") }, []string{"--tender", "DEMO-A", "--bidder", "B001"}, "peer down"},
	}
	for name, tc := range cases {
		f := guaranteeFixture(t)
		tc.mutate(f)
		if code, out, e := f.run(tc.args...); code != 1 || out != "" || !strings.Contains(e, tc.want) {
			t.Errorf("%s: code %d out %q err %q (want %q)", name, code, out, e, tc.want)
		}
	}
	// the wrong issuer and serial prefix
	f := newAttFixture(t, jws.Attestation{Claims: jws.Claims{Iss: "EvilMSP", Sub: "BG-1"}, TenderID: "DEMO-A", BidderID: "B001"}, jws.BankKid)
	if code, _, e := f.run("--tender", "DEMO-A", "--bidder", "B001"); code != 1 || !strings.Contains(e, "issuer") {
		t.Errorf("issuer: %d %q", code, e)
	}
	f = newAttFixture(t, jws.Attestation{Claims: jws.Claims{Iss: jws.BankIssuer, Sub: "PS-1"}, TenderID: "DEMO-A", BidderID: "B001"}, jws.BankKid)
	f.h.ledger.results["GetBid"] = `{"securityVerified":true,"securityRef":"x"}`
	if code, _, e := f.run("--tender", "DEMO-A", "--bidder", "B001"); code != 1 || !strings.Contains(e, "BG- serial") {
		t.Errorf("serial: %d %q", code, e)
	}
}

func b64(s string) string {
	const enc = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	b := []byte(s)
	var out []byte
	for i := 0; i < len(b); i += 3 {
		var n uint32
		cnt := 0
		for j := 0; j < 3; j++ {
			n <<= 8
			if i+j < len(b) {
				n |= uint32(b[i+j])
				cnt++
			}
		}
		for j := 0; j < cnt+1; j++ {
			out = append(out, enc[(n>>(18-6*uint(j)))&63])
		}
	}
	return string(out)
}

func TestVerifyAttestationPerformance(t *testing.T) {
	f := newAttFixture(t, jws.Attestation{Claims: jws.Claims{Iss: jws.BankIssuer, Sub: "PS-4"}, TenderID: "DEMO-A", Amount: 70000}, jws.BankKid)
	f.h.ledger.results["GetTender"] = fmt.Sprintf(`{"performanceSecurityRef":%q}`, f.chainRef)
	if code, out, e := f.run("--kind", "performance", "--tender", "DEMO-A", "--amount", "70000"); code != 0 || !strings.HasPrefix(out, "verified performance PS-4") {
		t.Fatalf("%d %q %q", code, out, e)
	}
	if code, out, _ := f.run("--kind", "performance", "--tender", "DEMO-A"); code != 0 || !strings.Contains(out, "amount 70000 was not checked against the ledger") {
		t.Fatalf("no --amount: %d %q", code, out)
	}
	if code, _, e := f.run("--kind", "performance", "--tender", "DEMO-A", "--amount", "1"); code != 1 || !strings.Contains(e, "--amount") {
		t.Fatalf("amount: %d %q", code, e)
	}
	f.h.ledger.results["GetTender"] = `{"performanceSecurityRef":""}`
	if code, _, e := f.run("--kind", "performance", "--tender", "DEMO-A"); code != 1 || !strings.Contains(e, "no performance security") {
		t.Fatalf("none: %d %q", code, e)
	}
	g := newAttFixture(t, jws.Attestation{Claims: jws.Claims{Iss: jws.BankIssuer, Sub: "BG-4"}, TenderID: "DEMO-A"}, jws.BankKid)
	g.h.ledger.results["GetTender"] = `{"performanceSecurityRef":"x"}`
	if code, _, e := g.run("--kind", "performance", "--tender", "DEMO-A"); code != 1 || !strings.Contains(e, "PS- serial") {
		t.Fatalf("serial: %d %q", code, e)
	}
}

func TestVerifyAttestationPayment(t *testing.T) {
	f := newAttFixture(t, jws.Attestation{Claims: jws.Claims{Iss: jws.IBASIssuer, Sub: "IBAS-DEMO-A-1"}, TenderID: "DEMO-A", N: 1, EvidenceHash: "abc"}, jws.IBASKid)
	set := func(status, ev, ref string) {
		f.h.ledger.results["GetMilestone"] = fmt.Sprintf(`{"status":%q,"evidenceHash":%q,"paymentRef":%q}`, status, ev, ref)
	}
	set("PAID", "abc", f.chainRef)
	if code, out, e := f.run("--kind", "payment", "--tender", "DEMO-A", "--milestone", "1"); code != 0 || !strings.HasPrefix(out, "verified payment IBAS-DEMO-A-1") {
		t.Fatalf("%d %q %q", code, out, e)
	}
	for name, tc := range map[string]struct {
		status, ev, ref string
		args            []string
		want            string
	}{
		"not paid":         {"APPROVED", "abc", "", []string{"--milestone", "1"}, "not PAID"},
		"evidence differs": {"PAID", "zzz", f.chainRef, []string{"--milestone", "1"}, "evidence"},
		"other milestone":  {"PAID", "abc", f.chainRef, []string{"--milestone", "2"}, "serial"},
		"other ref":        {"PAID", "abc", "IBAS-DEMO-A-1." + strings.Repeat("1", 64), []string{"--milestone", "1"}, "hashes to"},
	} {
		set(tc.status, tc.ev, tc.ref)
		if code, _, e := f.run(append([]string{"--kind", "payment", "--tender", "DEMO-A"}, tc.args...)...); code != 1 || !strings.Contains(e, tc.want) {
			t.Errorf("%s: %d %q", name, code, e)
		}
	}
	f.h.ledger.results["GetMilestone"] = fmt.Sprintf(`{"status":"PAID","evidenceHash":"abc","paymentRef":%q,"amount":5}`, f.chainRef)
	if code, _, e := f.run("--kind", "payment", "--tender", "DEMO-A", "--milestone", "1"); code != 1 || !strings.Contains(e, "attested amount 0 differs from the ledger's 5") {
		t.Errorf("amount: %d %q", code, e)
	}
	// claim n differs from the serial's milestone
	g := newAttFixture(t, jws.Attestation{Claims: jws.Claims{Iss: jws.IBASIssuer, Sub: "IBAS-DEMO-A-1"}, TenderID: "DEMO-A", N: 7, EvidenceHash: "abc"}, jws.IBASKid)
	g.h.ledger.results["GetMilestone"] = fmt.Sprintf(`{"status":"PAID","evidenceHash":"abc","paymentRef":%q}`, g.chainRef)
	if code, _, e := g.run("--kind", "payment", "--tender", "DEMO-A", "--milestone", "1"); code != 1 || !strings.Contains(e, "milestone 7") {
		t.Errorf("n: %d %q", code, e)
	}
}

func TestVerifyAttestationUsageAndFiles(t *testing.T) {
	f := guaranteeFixture(t)
	for name, args := range map[string][]string{
		"no tender":      {"--bidder", "B001"},
		"no bidder":      {"--tender", "DEMO-A"},
		"unknown kind":   {"--kind", "loan", "--tender", "DEMO-A"},
		"payment no n":   {"--kind", "payment", "--tender", "DEMO-A"},
		"extra argument": {"--tender", "DEMO-A", "--bidder", "B001", "x"},
	} {
		if code, _, _ := f.run(args...); code != 2 {
			t.Errorf("%s: %d", name, code)
		}
	}
	f.jwsFile = "/nonexistent"
	if code, _, _ := f.run("--tender", "DEMO-A", "--bidder", "B001"); code != 1 {
		t.Error("missing jws file")
	}
	g := guaranteeFixture(t)
	g.pubFile = "/nonexistent"
	if code, _, _ := g.run("--tender", "DEMO-A", "--bidder", "B001"); code != 1 {
		t.Error("missing pub file")
	}
	g.pubFile = g.jwsFile // not a PEM
	if code, _, e := g.run("--tender", "DEMO-A", "--bidder", "B001"); code != 1 || !strings.Contains(e, "PEM") {
		t.Errorf("pub not pem: %d %q", code, e)
	}
	// RSA / wrong-type public keys and oversized files are refused
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	g.pubFile = writePubPEM(t, t.TempDir(), &p384.PublicKey)
	if code, _, e := g.run("--tender", "DEMO-A", "--bidder", "B001"); code != 1 || !strings.Contains(e, "P-256") {
		t.Errorf("p384: %d %q", code, e)
	}
	big := filepath.Join(t.TempDir(), "big")
	os.WriteFile(big, []byte(strings.Repeat("a", maxAttestationFile+1)), 0o600)
	g.jwsFile = big
	if code, _, e := g.run("--tender", "DEMO-A", "--bidder", "B001"); code != 1 || !strings.Contains(e, "larger") {
		t.Errorf("big: %d %q", code, e)
	}
	bad := filepath.Join(t.TempDir(), "bad.pem")
	os.WriteFile(bad, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte("junk")}), 0o600)
	g.pubFile = bad
	g.jwsFile = f.jwsFile
	os.WriteFile(f.jwsFile, []byte(f.token), 0o600)
	if code, _, _ := g.run("--tender", "DEMO-A", "--bidder", "B001"); code != 1 {
		t.Error("junk DER")
	}
}
