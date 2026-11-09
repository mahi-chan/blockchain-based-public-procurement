package fabric

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestOrgTableMatchesPlan(t *testing.T) {
	want := map[string][3]string{
		"bppa":    {"BPPAMSP", "localhost:7051", "peer0.bppa.pcbd.bd"},
		"bcc":     {"BCCMSP", "localhost:8051", "peer0.bcc.pcbd.bd"},
		"cag":     {"CAGMSP", "localhost:9051", "peer0.cag.pcbd.bd"},
		"acc":     {"ACCMSP", "localhost:10051", "peer0.acc.pcbd.bd"},
		"civil":   {"CivilMSP", "localhost:11051", "peer0.civil.pcbd.bd"},
		"lged":    {"LGEDMSP", "localhost:14051", "peer0.lged.pcbd.bd"},
		"bb":      {"BankOracleMSP", "", ""},
		"finance": {"FinanceMSP", "", ""},
	}
	if len(Orgs) != len(want) {
		t.Fatalf("%d orgs, want %d", len(Orgs), len(want))
	}
	for k, w := range want {
		o, ok := Orgs[k]
		if !ok {
			t.Fatalf("missing org %s", k)
		}
		if o.Key != k || o.MSPID != w[0] || o.PeerEndpoint != w[1] || o.PeerHost != w[2] || o.Domain != k+".pcbd.bd" {
			t.Errorf("%s: %+v", k, o)
		}
	}
}

func TestUserMSPPath(t *testing.T) {
	org, user, err := ParseIdentity("lged/pe1")
	if err != nil {
		t.Fatal(err)
	}
	got := userMSPPath("/n", org, user)
	want := "/n/organizations/peerOrganizations/lged.pcbd.bd/users/pe1@lged.pcbd.bd/msp"
	if got != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestGatewayPeerForClientOnlyOrg(t *testing.T) {
	org, _, err := ParseIdentity("bb/bank1")
	if err != nil {
		t.Fatal(err)
	}
	if gw := gatewayOrg(org); gw.PeerHost != "peer0.bppa.pcbd.bd" || gw.Key != "bppa" {
		t.Fatalf("gateway org %+v", gw)
	}
	lged, _, _ := ParseIdentity("lged/pe1")
	if gw := gatewayOrg(lged); gw.Key != "lged" {
		t.Fatalf("lged should use its own peer, got %+v", gw)
	}
}

func TestPeerTLSCAPath(t *testing.T) {
	got := peerTLSCAPath("/n", Orgs["bppa"])
	want := "/n/organizations/peerOrganizations/bppa.pcbd.bd/peers/peer0.bppa.pcbd.bd/tls/ca.crt"
	if got != want {
		t.Fatalf("got %s", got)
	}
}

func TestUnknownOrgRejected(t *testing.T) {
	for _, bad := range []string{"nope/user", "lged", "lged/", "/pe1", "", "lged/a/b", "lged/../x"} {
		if _, _, err := ParseIdentity(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	_, _, err := ParseIdentity("nope/user")
	if err == nil || !strings.Contains(err.Error(), "unknown organisation") {
		t.Fatalf("err = %v", err)
	}
}

func TestResolveMSPs(t *testing.T) {
	got, err := resolveMSPs([]string{"lged", "BPPAMSP", "bcc"})
	if err != nil || !reflect.DeepEqual(got, []string{"LGEDMSP", "BPPAMSP", "BCCMSP"}) {
		t.Fatalf("got %v err %v", got, err)
	}
	if _, err := resolveMSPs([]string{"nope"}); err == nil {
		t.Fatal("unknown org accepted")
	}
	if _, err := resolveMSPs(nil); err == nil {
		t.Fatal("empty org list accepted")
	}
}

func TestConfigDefaultsAndEnv(t *testing.T) {
	c, err := ConfigFromEnv(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if c.Channel != "procurement" || c.Chaincode != "procurechain" || c.Contract != "" || c.PeerEndpoint != "" {
		t.Fatalf("defaults %+v", c)
	}
	if c.EvaluateTimeout != 10*time.Second || c.EndorseTimeout != 30*time.Second ||
		c.SubmitTimeout != 15*time.Second || c.CommitTimeout != 60*time.Second {
		t.Fatalf("timeouts %+v", c)
	}
	env := map[string]string{"PCBD_CHANNEL": "other", "PCBD_PEER_ENDPOINT": "peer.example:7051", "PCBD_COMMIT_TIMEOUT": "5s"}
	c, err = ConfigFromEnv(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if c.Channel != "other" || c.PeerEndpoint != "peer.example:7051" || c.CommitTimeout != 5*time.Second {
		t.Fatalf("env %+v", c)
	}
}

func TestConfigRejectsBadTimeouts(t *testing.T) {
	for _, bad := range []string{"garbage", "0s", "-5s", "10"} {
		env := map[string]string{"PCBD_COMMIT_TIMEOUT": bad}
		_, err := ConfigFromEnv(func(k string) string { return env[k] })
		if err == nil || !strings.Contains(err.Error(), "PCBD_COMMIT_TIMEOUT") {
			t.Errorf("%q: err = %v", bad, err)
		}
	}
}

// fabric-ca attribute extension OID 1.2.3.4.5.6.7.8.1
var oidAttrs = asn1.ObjectIdentifier{1, 2, 3, 4, 5, 6, 7, 8, 1}

func writeTestMSP(t *testing.T, dir string, attrs string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "u"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	if attrs != "" {
		tpl.ExtraExtensions = []pkix.Extension{{Id: oidAttrs, Value: []byte(attrs)}}
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kder, _ := x509.MarshalPKCS8PrivateKey(key)
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(dir, "signcerts"), 0o700))
	must(os.MkdirAll(filepath.Join(dir, "keystore"), 0o700))
	must(os.WriteFile(filepath.Join(dir, "signcerts", "cert.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644))
	must(os.WriteFile(filepath.Join(dir, "keystore", "priv_sk"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kder}), 0o600))
}

func TestLoadIdentityFilesAndAttributes(t *testing.T) {
	dir := t.TempDir()
	writeTestMSP(t, dir, `{"attrs":{"role":"BIDDER","bidderId":"B001"}}`)
	cert, key, err := loadIdentityFiles(dir)
	if err != nil || cert == nil || key == nil {
		t.Fatalf("load: %v", err)
	}
	if v, ok := CertAttribute(cert, "bidderId"); !ok || v != "B001" {
		t.Fatalf("bidderId = %q %v", v, ok)
	}
	if v, ok := CertAttribute(cert, "role"); !ok || v != "BIDDER" {
		t.Fatalf("role = %q %v", v, ok)
	}
	if _, ok := CertAttribute(cert, "missing"); ok {
		t.Fatal("missing attribute reported present")
	}
}

func TestCertWithoutAttributes(t *testing.T) {
	dir := t.TempDir()
	writeTestMSP(t, dir, "")
	cert, _, err := loadIdentityFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := CertAttribute(cert, "role"); ok {
		t.Fatal("attribute found in plain cert")
	}
}

func TestLoadIdentityFilesMissing(t *testing.T) {
	_, _, err := loadIdentityFiles(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "enroll") {
		t.Fatalf("expected a hint about enrollment, got %v", err)
	}
}

func TestFirstFileRefusesAmbiguousDirectory(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"b_sk", "a_sk"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, err := firstFile(dir)
	if err == nil || !strings.Contains(err.Error(), "a_sk, b_sk") {
		t.Fatalf("err = %v, want both files named", err)
	}
	one := t.TempDir()
	if err := os.WriteFile(filepath.Join(one, "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := firstFile(one); err != nil || filepath.Base(got) != "x" {
		t.Fatalf("got %q %v", got, err)
	}
}
