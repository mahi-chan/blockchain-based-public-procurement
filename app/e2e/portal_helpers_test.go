//go:build integration

package e2e

import (
	"cmp"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"html"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Fixed loopback ports of the two oracle simulators (the same as scripts/demo.sh).
const (
	bankAddr = "127.0.0.1:18091"
	ibasAddr = "127.0.0.1:18092"
)

// buildBin builds ./cmd/<pkg> in app/ into a temporary directory and returns the binary path.
func buildBin(t *testing.T, root, pkg string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), pkg)
	cmd := exec.Command("go", "build", "-o", out, "./cmd/"+pkg) // #nosec G204 -- fixed package names
	cmd.Dir = filepath.Join(root, "app")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", pkg, err, tail(string(b), 30))
	}
	return out
}

// proc is a long-lived child process; exited closes when it ends and log is its output file.
type proc struct {
	exited chan struct{}
	log    string
}

// startProc runs a long-lived process, streams its output to .ci/artifacts/<log> as it is produced (so a killed CI
// job still leaves the log) and kills it when the test ends.
func startProc(t *testing.T, root, log, bin string, args ...string) *proc {
	t.Helper()
	dir := filepath.Join(root, ".ci", "artifacts")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, log), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600) // #nosec G304 -- fixed artifact name
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, args...) // #nosec G204 -- binaries built by this test
	cmd.Dir = root
	cmd.Stdout, cmd.Stderr = f, f
	if err := cmd.Start(); err != nil {
		_ = f.Close()
		t.Fatalf("start %s: %v", log, err)
	}
	p := &proc{exited: make(chan struct{}), log: f.Name()}
	go func() {
		_ = cmd.Wait()
		close(p.exited)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-p.exited
		_ = f.Close()
	})
	return p
}

// failIfExited fails the test with the tail of the process log when the process has already ended.
func (p *proc) failIfExited(t *testing.T) {
	t.Helper()
	select {
	case <-p.exited:
		out, _ := os.ReadFile(p.log) // #nosec G304 -- own artifact
		t.Fatalf("%s exited early (port already in use?):\n%s", filepath.Base(p.log), tail(string(out), 15))
	default:
	}
}

type oracles struct{ BankURL, BankCA, ClientCert, ClientKey string }

func writePEM(t *testing.T, path, typ string, der []byte) {
	t.Helper()
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
}

// startOracles starts the bank and IBAS simulators behind mutual TLS. The client CA key lives only in this process.
func startOracles(t *testing.T, root, state string, startBlock uint64) oracles {
	t.Helper()
	cdir, odir := filepath.Join(state, "oracle-client"), filepath.Join(state, "oracle")
	for _, d := range []string{cdir, odir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "pcbd-e2e-client-ca"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caTpl, caTpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(caDER)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "pcbd-portal"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	kder, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	o := oracles{BankURL: "https://" + bankAddr, BankCA: filepath.Join(odir, "bank-tls.crt"),
		ClientCert: filepath.Join(cdir, "portal.crt"), ClientKey: filepath.Join(cdir, "portal.key")}
	writePEM(t, filepath.Join(cdir, "ca.crt"), "CERTIFICATE", caDER)
	writePEM(t, o.ClientCert, "CERTIFICATE", der)
	writePEM(t, o.ClientKey, "PRIVATE KEY", kder)

	bin := buildBin(t, root, "pcbd-oracle")
	common := []string{"--state-dir", odir, "--client-ca", filepath.Join(cdir, "ca.crt"), "--allow-client", "pcbd-portal", "--network", filepath.Join(root, "network")}
	procs := map[string]*proc{}
	procs["bank"] = startProc(t, root, "e2e-portal-bank.log", bin, append([]string{"bank", "--listen", bankAddr, "--perf-endorsers", "lged,bppa,cag"}, common...)...)
	procs["ibas"] = startProc(t, root, "e2e-portal-ibas.log", bin, append([]string{"ibas", "--listen", ibasAddr, "--start-block", strconv.FormatUint(startBlock, 10)}, common...)...)

	cert, err := tls.LoadX509KeyPair(o.ClientCert, o.ClientKey)
	if err != nil {
		t.Fatal(err)
	}
	for name, addr := range map[string]string{"bank": bankAddr, "ibas": ibasAddr} {
		pool := x509.NewCertPool()
		eventuallyFor(t, 60*time.Second, name+" oracle healthz", func() error {
			procs[name].failIfExited(t)
			pemBytes, err := os.ReadFile(filepath.Join(odir, name+"-tls.crt"))
			if err != nil {
				return err
			}
			pool.AppendCertsFromPEM(pemBytes)
			c := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}}}
			resp, err := c.Get("https://" + addr + "/healthz")
			if err != nil {
				return err
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != 200 {
				return fmt.Errorf("status %d", resp.StatusCode)
			}
			return nil
		})
	}
	return o
}

// eventuallyFor is eventually with its own timeout.
func eventuallyFor(t *testing.T, d time.Duration, what string, f func() error) {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		err := f()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: %v", what, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// startPortal creates the accounts, starts pcbd-api on a free loopback port and returns its base URL and the
// identity -> password map from the account sheet.
func startPortal(t *testing.T, root, state string, o oracles) (base string, creds map[string]string) {
	t.Helper()
	bin := buildBin(t, root, "pcbd-api")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	sheet := filepath.Join(t.TempDir(), "account-sheet.txt")
	if out, err := exec.Command(bin, "accounts", "init", "--state", state, "--sheet", sheet).CombinedOutput(); err != nil { // #nosec G204 -- test binary
		t.Fatalf("accounts init: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(sheet) // #nosec G304 -- file made above
	if err != nil {
		t.Fatal(err)
	}
	creds = map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) >= 4 && strings.Contains(f[len(f)-2], "-") {
			creds[strings.Replace(f[len(f)-2], "-", "/", 1)] = f[len(f)-1]
		}
	}
	if len(creds) != 16 {
		t.Fatalf("account sheet has %d accounts, want 16", len(creds))
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	portal := startProc(t, root, "e2e-portal.log", bin, "--listen", addr, "--network", filepath.Join(root, "network"), "--state", state, "--timescale", "demo",
		"--bank-url", o.BankURL, "--bank-ca", o.BankCA, "--oracle-client-cert", o.ClientCert, "--oracle-client-key", o.ClientKey)
	base = "http://" + addr
	hc := &http.Client{Timeout: 3 * time.Second}
	eventuallyFor(t, 60*time.Second, "portal healthz", func() error {
		portal.failIfExited(t)
		resp, err := hc.Get(base + "/healthz") // #nosec G107 -- loopback test server
		if err != nil {
			return err
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 200 {
			return fmt.Errorf("status %d", resp.StatusCode)
		}
		return nil
	})
	return base, creds
}

// browser is one signed-in (or anonymous) person: its own cookie jar, form tokens taken from the pages like a real browser.
type browser struct {
	t        *testing.T
	base     string
	identity string
	origin   string // Origin header of POSTs; empty means the portal's own
	c        *http.Client
}

func newBrowser(t *testing.T, base string) *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{t: t, base: base, c: &http.Client{Jar: jar, Timeout: 90 * time.Second}}
}

var (
	csrfRe   = regexp.MustCompile(`name="csrf" value="([^"]*)"`)
	txidRe   = regexp.MustCompile(`class="mono txid">([^<]+)<`)
	summary  = regexp.MustCompile(`<li><a href="[^"]*">([^<]*)</a></li>`)
	signerRe = regexp.MustCompile(`id="signer">([^<]*)<`)
)

// do sends a request (POST when v != nil) and returns the status and body after following redirects.
func (b *browser) do(path string, v url.Values) (int, string) {
	b.t.Helper()
	var req *http.Request
	var err error
	if v == nil {
		req, err = http.NewRequest("GET", b.base+path, nil)
	} else {
		req, err = http.NewRequest("POST", b.base+path, strings.NewReader(v.Encode()))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Origin", cmp.Or(b.origin, b.base))
		}
	}
	if err != nil {
		b.t.Fatal(err)
	}
	resp, err := b.c.Do(req)
	if err != nil {
		b.t.Fatalf("%s %s: %v", req.Method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func (b *browser) get(path string) string {
	b.t.Helper()
	code, body := b.do(path, nil)
	if code != 200 {
		b.t.Fatalf("%s GET %s: status %d: %s", b.who(), path, code, problem(body))
	}
	return body
}

func (b *browser) who() string {
	if b.identity == "" {
		return "anonymous"
	}
	return b.identity
}

// problem is the error-summary text of a page, or the start of the body.
func problem(body string) string {
	var msgs []string
	for _, m := range summary.FindAllStringSubmatch(body, -1) {
		msgs = append(msgs, html.UnescapeString(m[1]))
	}
	if len(msgs) == 0 {
		return tail(body, 3)
	}
	return strings.Join(msgs, "; ")
}

// tryLogin returns the status and body of the login POST (after the redirect to the inbox on success).
func (b *browser) tryLogin(user, pw string) (int, string) {
	b.t.Helper()
	page := b.get("/login")
	m := csrfRe.FindStringSubmatch(page)
	if m == nil {
		b.t.Fatal("login page has no csrf field")
	}
	code, body := b.do("/login", url.Values{"csrf": {html.UnescapeString(m[1])}, "next": {"/inbox"}, "username": {username(user)}, "password": {pw}})
	if code == 200 && strings.Contains(body, `id="who"`) && strings.Contains(body, username(user)) { // the inbox of this account
		b.identity = user
	}
	return code, body
}

func username(identity string) string { return strings.ReplaceAll(identity, "/", "-") }

func (b *browser) login(user, pw string) {
	b.t.Helper()
	if code, body := b.tryLogin(user, pw); code != 200 || b.identity != user {
		b.t.Fatalf("login as %s: status %d, no session: %s", user, code, problem(body))
	}
}

// post loads the form (for its csrf token and a role check), submits v and returns the final status and body.
func (b *browser) post(path string, v url.Values) (int, string) {
	b.t.Helper()
	m := csrfRe.FindStringSubmatch(b.get(path))
	if m == nil {
		b.t.Fatalf("%s: form %s has no csrf field", b.who(), path)
	}
	f := url.Values{"csrf": {html.UnescapeString(m[1])}}
	for k, vs := range v {
		f[k] = vs
	}
	return b.do(path, f)
}

// act runs one step through its form and returns every transaction ID on the confirmation page. It checks that the
// confirmation names the signed-in identity as the signer.
func (b *browser) act(path string, v url.Values) (txIDs []string, body string) {
	b.t.Helper()
	code, body := b.post(path, v)
	if code != 200 || !strings.Contains(body, `class="confirmation"`) {
		b.t.Fatalf("%s POST %s: status %d: %s", b.who(), path, code, problem(body))
	}
	if m := signerRe.FindStringSubmatch(body); m == nil || html.UnescapeString(m[1]) != b.identity {
		b.t.Errorf("%s POST %s: confirmation signer %v, want %s", b.who(), path, m, b.identity)
	}
	for _, m := range txidRe.FindAllStringSubmatch(body, -1) {
		txIDs = append(txIDs, m[1])
	}
	return txIDs, body
}

// actTx is act for steps that must commit a transaction: the confirmation lists at least one transaction ID.
func (b *browser) actTx(path string, v url.Values) (txIDs []string, body string) {
	b.t.Helper()
	txIDs, body = b.act(path, v)
	if len(txIDs) == 0 {
		b.t.Fatalf("%s POST %s: the confirmation lists no transaction ID", b.who(), path)
	}
	return txIDs, body
}

// actFail runs a step that must be refused with wantCode and a message containing wantText.
func (b *browser) actFail(path string, v url.Values, wantCode int, wantText string) {
	b.t.Helper()
	code, body := b.post(path, v)
	if code != wantCode || !strings.Contains(html.UnescapeString(body), wantText) {
		b.t.Fatalf("%s POST %s: want %d with %q, got %d: %s", b.who(), path, wantCode, wantText, code, problem(body))
	}
}

// testPortalLogin: a correct login shows the role's inbox, a wrong password shows the error summary and no session.
func testPortalLogin(t *testing.T, base string, creds map[string]string) {
	t.Helper()
	b := newBrowser(t, base)
	if code, body := b.tryLogin("lged/pe1", "wrong-"+creds["lged/pe1"]); code != 401 || !strings.Contains(body, "Username or password is incorrect") {
		t.Fatalf("wrong password: status %d: %s", code, problem(body))
	}
	if _, body := b.do("/inbox", nil); strings.Contains(body, "Publish a new tender") {
		t.Fatal("a failed login opened a session")
	}
	b.login("lged/pe1", creds["lged/pe1"])
	if inbox := b.get("/inbox"); !strings.Contains(inbox, "Publish a new tender") || !strings.Contains(inbox, "lged-pe1") {
		t.Fatalf("PE inbox lacks the publish task or the account: %s", tail(inbox, 5))
	}
}

// TestPortalSmoke starts the oracles and the portal on a running dev network (PCBD_E2E_PORTAL_SMOKE=1) and checks login.
func TestPortalSmoke(t *testing.T) {
	if os.Getenv("PCBD_E2E_PORTAL_SMOKE") != "1" {
		t.Skip("set PCBD_E2E_PORTAL_SMOKE=1 with a running, deployed dev network")
	}
	root := repoRoot(t)
	state := filepath.Join(t.TempDir(), "state")
	o := startOracles(t, root, state, newEnv(t, root).height(t, "bppa/Admin"))
	base, creds := startPortal(t, root, state, o)
	testPortalLogin(t, base, creds)
}
