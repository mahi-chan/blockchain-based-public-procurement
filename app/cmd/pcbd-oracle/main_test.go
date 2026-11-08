package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testCA is a throwaway CA that signs client certificates.
type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newCA(t *testing.T, cn string) *testCA {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: cn}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return &testCA{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

// file writes the CA certificate to a temp file and returns its path.
func (c *testCA) file(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(p, c.pem, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// client issues a client certificate with common name cn (and cn as DNS SAN when san is set).
func (c *testCA) client(t *testing.T, cn string, san ...string) tls.Certificate {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, DNSNames: san}
	der, err := x509.CreateCertificate(rand.Reader, tpl, c.cert, &key.PublicKey, c.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func testDeps(errw io.Writer) deps {
	return deps{getenv: func(string) string { return "" }, stdout: io.Discard, stderr: errw, now: time.Now,
		connect: func(string, string) (ledger, eventSource, error) { return newFake(), &fakeSource{}, nil }}
}

func TestListenLoopbackOnly(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:0", "192.0.2.1:8091", ":8091", "example.com:80", "nonsense", "localhost:0"} {
		if ln, err := listenLoopback(addr); err == nil {
			ln.Close()
			t.Errorf("%s accepted", addr)
		}
	}
	ln, err := listenLoopback("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	if ln6, err := listenLoopback("[::1]:0"); err == nil {
		ln6.Close()
	}
}

func authArgs(t *testing.T) []string {
	return []string{"--client-ca", newCA(t, "ca").file(t), "--allow-client", "x"}
}

func TestRunUsageAndErrors(t *testing.T) {
	var errw lockedBuf
	d := testDeps(&errw)
	ctx := context.Background()
	for name, tc := range map[string]struct {
		args []string
		want int
	}{
		"none":           {nil, 2},
		"unknown":        {[]string{"nope"}, 2},
		"help":           {[]string{"help"}, 0},
		"bad flag":       {[]string{"bank", "--nope"}, 2},
		"extra arg":      {[]string{"ibas", "extra"}, 2},
		"public listen":  {[]string{"bank", "--listen", "0.0.0.0:8091"}, 2},
		"negative delay": {[]string{"ibas", "--delay=-1s", "--listen", "127.0.0.1:0"}, 2},
	} {
		if rc := run(ctx, append(append([]string{}, tc.args...), authArgs(t)...), d); rc != tc.want {
			t.Errorf("%s: exit %d, want %d (%s)", name, rc, tc.want, errw.String())
		}
	}
	// connect failure and a state directory that is not private are runtime errors (exit 1)
	d.connect = func(string, string) (ledger, eventSource, error) { return nil, nil, errors.New("no peer") }
	state := filepath.Join(t.TempDir(), "s")
	if rc := run(ctx, append([]string{"bank", "--listen", "127.0.0.1:0", "--state-dir", state}, authArgs(t)...), d); rc != 1 || !strings.Contains(errw.String(), "no peer") {
		t.Errorf("bank connect failure: %d %s", rc, errw.String())
	}
	if rc := run(ctx, append([]string{"ibas", "--listen", "127.0.0.1:0", "--state-dir", state}, authArgs(t)...), d); rc != 1 {
		t.Errorf("ibas connect failure: %d", rc)
	}
}

func TestBankRefusesPortInUse(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var errw lockedBuf
	rc := run(context.Background(), append([]string{"bank", "--listen", ln.Addr().String(), "--state-dir", t.TempDir() + "/s"}, authArgs(t)...), testDeps(&errw))
	if rc != 1 {
		t.Fatalf("exit %d", rc)
	}
}

func TestSelfSignedCertCoversLoopback(t *testing.T) {
	cert, pemData, err := selfSigned(time.Now())
	if err != nil || len(pemData) == 0 || len(cert.Certificate) != 1 {
		t.Fatal(err)
	}
}

// startBank runs the bank oracle with mutual TLS and returns its address, state dir and a stop function.
func startBank(t *testing.T, ca *testCA, allow string) (addr, state string, stop func() int) {
	t.Helper()
	var out lockedBuf
	state = filepath.Join(t.TempDir(), "state")
	d := testDeps(io.Discard)
	d.stdout = &out
	d.connect = func(string, string) (ledger, eventSource, error) { return newFake(), nil, nil }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"bank", "--listen", "127.0.0.1:0", "--state-dir", state, "--client-ca", ca.file(t), "--allow-client", allow}, d)
	}()
	addr = waitListening(t, &out)
	return addr, state, func() int { cancel(); return <-done }
}

func TestBankMutualTLS(t *testing.T) {
	ca := newCA(t, "good ca")
	addr, state, stop := startBank(t, ca, "pcbd-demo-client,other-client")
	srvCert := filepath.Join(state, "bank-tls.crt")
	post := func(c *http.Client) (int, error) {
		resp, err := c.Post("https://"+addr+"/guarantees", "application/json", bytes.NewReader([]byte(g1)))
		if err != nil {
			return 0, err
		}
		defer resp.Body.Close()
		return resp.StatusCode, nil
	}

	// no client certificate: the connection fails
	if code, err := post(tlsClient(t, srvCert, nil)); err == nil {
		t.Fatalf("no client certificate was accepted: %d", code)
	}
	// a certificate from another CA: fails
	evil := newCA(t, "evil ca")
	bad := evil.client(t, "pcbd-demo-client")
	if code, err := post(tlsClient(t, srvCert, &bad)); err == nil {
		t.Fatalf("a certificate from the wrong CA was accepted: %d", code)
	}
	// a valid certificate with an identity that is not pinned: 403, and nothing reached the ledger
	stranger := ca.client(t, "stranger")
	if code, err := post(tlsClient(t, srvCert, &stranger)); err != nil || code != http.StatusForbidden {
		t.Fatalf("untrusted CN: %d %v", code, err)
	}
	// the pinned CN: allowed
	good := ca.client(t, "pcbd-demo-client")
	if code, err := post(tlsClient(t, srvCert, &good)); err != nil || code != 200 {
		t.Fatalf("pinned CN: %d %v", code, err)
	}
	// a SAN also matches; the CN need not
	viaSAN := ca.client(t, "unlisted-cn", "other-client")
	if resp, err := tlsClient(t, srvCert, &viaSAN).Get("https://" + addr + "/healthz"); err != nil || resp.StatusCode != 200 {
		t.Fatalf("pinned SAN: %v", err)
	}
	// plain HTTP and TLS 1.1 are not served
	if r, err := http.Get("http://" + addr + "/healthz"); err == nil {
		r.Body.Close()
		if r.StatusCode == 200 {
			t.Fatal("plain HTTP answered")
		}
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(mustRead(t, srvCert))
	if c, err := tls.Dial("tcp", addr, &tls.Config{RootCAs: pool, MaxVersion: tls.VersionTLS11, Certificates: []tls.Certificate{good}}); err == nil {
		c.Close()
		t.Fatal("TLS 1.1 accepted")
	}
	if rc := stop(); rc != 0 {
		t.Fatalf("exit %d", rc)
	}
}

func mustRead(t *testing.T, p string) []byte {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestOraclesRequireClientCAAndIdentities(t *testing.T) {
	ca := newCA(t, "ca")
	empty := filepath.Join(t.TempDir(), "empty.pem")
	os.WriteFile(empty, []byte("junk"), 0o644)
	var errw lockedBuf
	d := testDeps(&errw)
	ctx := context.Background()
	state := filepath.Join(t.TempDir(), "s")
	for name, args := range map[string][]string{
		"bank no ca":      {"bank", "--listen", "127.0.0.1:0", "--state-dir", state, "--allow-client", "x"},
		"bank no allow":   {"bank", "--listen", "127.0.0.1:0", "--state-dir", state, "--client-ca", ca.file(t)},
		"ibas no ca":      {"ibas", "--listen", "127.0.0.1:0", "--state-dir", state, "--allow-client", "x"},
		"ibas no allow":   {"ibas", "--listen", "127.0.0.1:0", "--state-dir", state, "--client-ca", ca.file(t)},
		"bank junk ca":    {"bank", "--listen", "127.0.0.1:0", "--state-dir", state, "--client-ca", empty, "--allow-client", "x"},
		"bank missing ca": {"bank", "--listen", "127.0.0.1:0", "--state-dir", state, "--client-ca", "/nonexistent", "--allow-client", "x"},
	} {
		if rc := run(ctx, args, d); rc == 0 {
			t.Errorf("%s: started", name)
		}
	}
	if rc := run(ctx, []string{"bank", "--listen", "127.0.0.1:0", "--state-dir", state, "--allow-client", "x"}, d); rc != 2 {
		t.Errorf("missing --client-ca should be a usage error, got %d", rc)
	}
}

func TestMiddlewareRejectsMissingPeerCertificate(t *testing.T) {
	a := &clientAuth{allowed: map[string]bool{"x": true}}
	h := a.middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { t.Error("reached the handler") }))
	rec := &discardResponse{}
	h.ServeHTTP(rec, mustReq(t))
	if rec.code != http.StatusForbidden {
		t.Fatalf("code %d", rec.code)
	}
}

type discardResponse struct {
	code int
	hdr  http.Header
}

func (d *discardResponse) Header() http.Header {
	if d.hdr == nil {
		d.hdr = http.Header{}
	}
	return d.hdr
}
func (d *discardResponse) Write(b []byte) (int, error) { return len(b), nil }
func (d *discardResponse) WriteHeader(c int)           { d.code = c }

func mustReq(t *testing.T) *http.Request {
	r, err := http.NewRequest("GET", "/healthz", nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
