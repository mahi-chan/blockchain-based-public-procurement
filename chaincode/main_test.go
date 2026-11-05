package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func envGetter(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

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
	env["CHAINCODE_TLS_KEY_FILE"] = write("key.pem", "KEY")
	env["CHAINCODE_TLS_CERT_FILE"] = write("cert.pem", "CERT")
	if _, err := serverFromEnv(envGetter(env), nil); err == nil || !strings.Contains(err.Error(), "CHAINCODE_CLIENT_CA_FILE") {
		t.Fatalf("client CA must be required, err = %v", err)
	}
	env["CHAINCODE_CLIENT_CA_FILE"] = write("ca.pem", "CA")
	s, err := serverFromEnv(envGetter(env), nil)
	if err != nil || s.TLSProps.Disabled || string(s.TLSProps.Key) != "KEY" || string(s.TLSProps.Cert) != "CERT" || string(s.TLSProps.ClientCACerts) != "CA" {
		t.Fatalf("bad TLS props %+v err %v", s, err)
	}
	env["CHAINCODE_TLS_CERT_FILE"] = filepath.Join(dir, "missing.pem")
	if _, err := serverFromEnv(envGetter(env), nil); err == nil {
		t.Fatal("unreadable cert file must fail")
	}
}

func TestRunRejectsBadServerConfig(t *testing.T) {
	err := run(envGetter(map[string]string{"CHAINCODE_SERVER_ADDRESS": "0.0.0.0:9999"}))
	if err == nil || !strings.Contains(err.Error(), "CHAINCODE_ID") {
		t.Fatalf("err = %v", err)
	}
}
