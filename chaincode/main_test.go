package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func envGetter(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

// throwawayPEM returns a self-signed certificate and its private key, PEM encoded.
func throwawayPEM(t *testing.T) (certPEM, keyPEM string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "procurechain-ccaas"},
		DNSNames:  []string{"procurechain-ccaas"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}))
}

func TestServerFromEnvDisabledWithoutAddress(t *testing.T) {
	s, err := serverFromEnv(envGetter(nil), nil)
	if s != nil || err != nil {
		t.Fatalf("want nil,nil got %v,%v", s, err)
	}
}

func TestServerFromEnvPlaintext(t *testing.T) {
	env := map[string]string{"CHAINCODE_SERVER_ADDRESS": "0.0.0.0:9999", "CHAINCODE_ID": "procurechain_1.0:abc", "CHAINCODE_TLS_DISABLED": "true"}
	s, err := serverFromEnv(envGetter(env), nil)
	if err != nil || s == nil || s.Address != "0.0.0.0:9999" || s.CCID != "procurechain_1.0:abc" || !s.TLSProps.Disabled {
		t.Fatalf("bad server %+v err %v", s, err)
	}
}

func TestServerFromEnvRequiresChaincodeID(t *testing.T) {
	_, err := serverFromEnv(envGetter(map[string]string{"CHAINCODE_SERVER_ADDRESS": "0.0.0.0:9999", "CHAINCODE_TLS_DISABLED": "true"}), nil)
	if err == nil || !strings.Contains(err.Error(), "CHAINCODE_ID") {
		t.Fatalf("err = %v", err)
	}
}

func TestServerFromEnvTLSByDefault(t *testing.T) {
	dir := t.TempDir()
	certPEM, keyPEM := throwawayPEM(t)
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	env := map[string]string{"CHAINCODE_SERVER_ADDRESS": "0.0.0.0:9999", "CHAINCODE_ID": "id"}
	if _, err := serverFromEnv(envGetter(env), nil); err == nil || !strings.Contains(err.Error(), "CHAINCODE_TLS_KEY_FILE") {
		t.Fatalf("TLS must be required by default, err = %v", err)
	}
	env["CHAINCODE_TLS_KEY_FILE"] = write("key.pem", keyPEM)
	env["CHAINCODE_TLS_CERT_FILE"] = write("cert.pem", certPEM)
	if _, err := serverFromEnv(envGetter(env), nil); err == nil || !strings.Contains(err.Error(), "CHAINCODE_CLIENT_CA_FILE") {
		t.Fatalf("client CA must be required, err = %v", err)
	}
	env["CHAINCODE_CLIENT_CA_FILE"] = write("ca.pem", certPEM)
	s, err := serverFromEnv(envGetter(env), nil)
	if err != nil || s.TLSProps.Disabled || string(s.TLSProps.Key) != keyPEM || string(s.TLSProps.Cert) != certPEM || string(s.TLSProps.ClientCACerts) != certPEM {
		t.Fatalf("bad TLS props %+v err %v", s, err)
	}
	env["CHAINCODE_TLS_CERT_FILE"] = filepath.Join(dir, "missing.pem")
	if _, err := serverFromEnv(envGetter(env), nil); err == nil {
		t.Fatal("unreadable cert file must fail")
	}
}

// Garbage PEM must fail at startup and name the offending file, not at the first peer connection.
func TestServerFromEnvRejectsMalformedPEM(t *testing.T) {
	dir := t.TempDir()
	certPEM, keyPEM := throwawayPEM(t)
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := map[string]string{
		"CHAINCODE_SERVER_ADDRESS": "0.0.0.0:9999", "CHAINCODE_ID": "id",
		"CHAINCODE_TLS_KEY_FILE": write("key.pem", keyPEM), "CHAINCODE_TLS_CERT_FILE": write("cert.pem", certPEM),
		"CHAINCODE_CLIENT_CA_FILE": write("ca.pem", certPEM),
	}
	if _, err := serverFromEnv(envGetter(good), nil); err != nil {
		t.Fatal(err)
	}
	bad := write("bad.pem", "not a pem")
	for _, name := range []string{"CHAINCODE_TLS_KEY_FILE", "CHAINCODE_TLS_CERT_FILE", "CHAINCODE_CLIENT_CA_FILE"} {
		env := map[string]string{}
		for k, v := range good {
			env[k] = v
		}
		env[name] = bad
		_, err := serverFromEnv(envGetter(env), nil)
		if err == nil || !strings.Contains(err.Error(), bad) {
			t.Errorf("%s: err = %v, want it to name %s", name, err, bad)
		}
	}
	// a key that does not belong to the certificate
	_, otherKey := throwawayPEM(t)
	env := map[string]string{}
	for k, v := range good {
		env[k] = v
	}
	env["CHAINCODE_TLS_KEY_FILE"] = write("other.pem", otherKey)
	if _, err := serverFromEnv(envGetter(env), nil); err == nil {
		t.Error("mismatched key/cert must fail")
	}
}

func TestRunRejectsBadServerConfig(t *testing.T) {
	err := run(envGetter(map[string]string{"CHAINCODE_SERVER_ADDRESS": "0.0.0.0:9999", "PCBD_ALLOW_DEMOTIME": "1", "PCBD_ALLOW_SHOWCASETIME": "1"}))
	if err == nil || !strings.Contains(err.Error(), "CHAINCODE_ID") {
		t.Fatalf("err = %v", err)
	}
}
