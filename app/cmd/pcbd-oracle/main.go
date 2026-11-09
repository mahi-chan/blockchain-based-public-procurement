// Command pcbd-oracle runs the two oracle simulators of report section 8.2:
//
//	pcbd-oracle bank   bank-guarantee oracle: signs an ES256 JWS attestation and records
//	                   bid and performance security (R4, R14) as bb/bank1
//	pcbd-oracle ibas   iBAS++ payment oracle: reacts to PaymentRequested events and records
//	                   the payment (R16) as finance/ibas1
//
// Both listen on 127.0.0.1 only, over mutual TLS: a certificate generated for each run on the
// server side, and a client certificate from --client-ca whose identity is pinned by --allow-client. The chaincode does not verify the JWS; the simulator demonstrates the
// attestation format, the pinned key and replay protection.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"pcbd/internal/fabric"
	"pcbd/internal/sealed"
)

// ledger is the part of fabric.Session the oracles use (faked in tests).
type ledger interface {
	SubmitContext(ctx context.Context, fn string, args ...string) ([]byte, error)
	SubmitWithOrgsContext(ctx context.Context, orgs []string, fn string, args ...string) ([]byte, error)
	Evaluate(fn string, args ...string) ([]byte, error)
	Close()
}

// event is a chaincode event as the iBAS oracle sees it.
type event struct {
	Name    string
	Payload []byte
	Block   uint64
}

type eventSource interface {
	Events(ctx context.Context, startBlock uint64) (<-chan event, error)
}

type deps struct {
	getenv  func(string) string
	connect func(networkDir, user string) (ledger, eventSource, error)
	stdout  io.Writer
	stderr  io.Writer
	now     func() time.Time
}

// session adapts fabric.Session to ledger and eventSource.
type session struct{ *fabric.Session }

func (s session) Events(ctx context.Context, start uint64) (<-chan event, error) {
	in, err := s.Session.Events(ctx, start)
	if err != nil {
		return nil, err
	}
	out := make(chan event)
	go func() {
		defer close(out)
		for e := range in {
			select {
			case out <- event{Name: e.EventName, Payload: e.Payload, Block: e.BlockNumber}:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

func realDeps() deps {
	return deps{
		getenv: os.Getenv,
		connect: func(networkDir, user string) (ledger, eventSource, error) {
			s, err := fabric.Connect(networkDir, user)
			if err != nil {
				return nil, nil, err
			}
			return session{s}, session{s}, nil
		},
		stdout: os.Stdout,
		stderr: os.Stderr,
		now:    time.Now,
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], realDeps()))
}

const usageText = `Usage: pcbd-oracle <bank|ibas> [flags]

  bank  --client-ca FILE --allow-client CN[,CN...]
        --listen 127.0.0.1:8091 --network ./network --as bb/bank1 --state-dir .pcbd-oracle
        [--log FILE] [--perf-endorsers lged,bppa,cag]
        POST /guarantees           {"tenderID","bidderID","amount","validUntil"}  -> RecordBidSecurity
        POST /performance-securities {"tenderID","amount"}                        -> RecordPerformanceSecurity
        GET  /healthz
  ibas  --client-ca FILE --allow-client CN[,CN...]
        --listen 127.0.0.1:8092 --network ./network --as finance/ibas1 --state-dir .pcbd-oracle
        [--delay 0s] [--start-block 0]
        records a payment (RecordPayment) for each PaymentRequested event whose milestone is still APPROVED
        GET  /healthz

Both bind to a loopback address only and serve HTTPS with mutual TLS: the server certificate is generated
for each run (<state-dir>/<name>-tls.crt; its key is never written to disk); a client must present a
certificate signed by --client-ca (required) whose CN or SAN is listed in --allow-client (required), others get
403. Each oracle's ES256 signing key is <state-dir>/<name>-es256.key.pem (0600 in a 0700 directory), the public
key <state-dir>/<name>-es256.pub.pem; every issued JWS is kept in <state-dir>/attestations/ (0600).
`

func run(ctx context.Context, args []string, d deps) int {
	if len(args) == 0 {
		fmt.Fprint(d.stderr, usageText)
		return 2
	}
	var err error
	switch args[0] {
	case "bank":
		err = runBank(ctx, args[1:], d)
	case "ibas":
		err = runIbas(ctx, args[1:], d)
	case "help", "-h", "--help":
		fmt.Fprint(d.stdout, usageText)
		return 0
	default:
		fmt.Fprintf(d.stderr, "pcbd-oracle: unknown command %q\n\n%s", args[0], usageText)
		return 2
	}
	var u usageError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &u):
		fmt.Fprintf(d.stderr, "pcbd-oracle: %v\n", err)
		return 2
	default:
		fmt.Fprintf(d.stderr, "pcbd-oracle: %v\n", err)
		return 1
	}
}

type usageError string

func (e usageError) Error() string { return string(e) }

type commonFlags struct {
	listen, network, as, stateDir, clientCA, allowClient string
}

func newFlags(name string, d deps, defListen, defAs string) (*flag.FlagSet, *commonFlags) {
	c := &commonFlags{}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	net := "./network"
	if v := d.getenv("PCBD_NETWORK"); v != "" {
		net = v
	}
	fs.StringVar(&c.listen, "listen", defListen, "")
	fs.StringVar(&c.network, "network", net, "")
	fs.StringVar(&c.as, "as", defAs, "")
	fs.StringVar(&c.stateDir, "state-dir", ".pcbd-oracle", "")
	fs.StringVar(&c.clientCA, "client-ca", "", "")
	fs.StringVar(&c.allowClient, "allow-client", "", "")
	return fs, c
}

func parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return usageError(fmt.Sprintf("%s: %v", fs.Name(), err))
	}
	if fs.NArg() > 0 {
		return usageError(fmt.Sprintf("%s: unexpected argument %q", fs.Name(), fs.Arg(0)))
	}
	return nil
}

// validID is the chaincode's validID rule (chaincode/contract.go): 1-128 bytes of valid UTF-8, no '|',
// no control characters.
func validID(s string) bool {
	if s == "" || len(s) > 128 || !utf8.ValidString(s) || strings.Contains(s, "|") {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x10FFFF {
			return false
		}
	}
	return true
}

// clientAuth is the mutual TLS policy: the CA that signs client certificates and the identities allowed.
type clientAuth struct {
	pool    *x509.CertPool
	allowed map[string]bool
}

func loadClientAuth(caFile, allow string) (*clientAuth, error) {
	if caFile == "" {
		return nil, usageError("--client-ca is required (the CA that signs the callers' client certificates)")
	}
	ids := splitList(allow)
	if len(ids) == 0 {
		return nil, usageError("--allow-client is required (comma separated CN or SAN of the allowed callers)")
	}
	pemData, err := os.ReadFile(caFile) // #nosec G304 -- operator-supplied --client-ca file (deployment config)
	if err != nil {
		return nil, fmt.Errorf("cannot read --client-ca: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemData) {
		return nil, fmt.Errorf("--client-ca %s holds no certificate", caFile)
	}
	a := &clientAuth{pool: pool, allowed: map[string]bool{}}
	for _, id := range ids {
		a.allowed[id] = true
	}
	return a, nil
}

// permits reports whether the verified client certificate has an allowed CN or SAN.
func (a *clientAuth) permits(cert *x509.Certificate) bool {
	if a.allowed[cert.Subject.CommonName] {
		return true
	}
	for _, n := range cert.DNSNames {
		if a.allowed[n] {
			return true
		}
	}
	for _, n := range cert.EmailAddresses {
		if a.allowed[n] {
			return true
		}
	}
	for _, u := range cert.URIs {
		if a.allowed[u.String()] {
			return true
		}
	}
	return false
}

// middleware answers 403 unless the (already chain-verified) client certificate is pinned.
func (a *clientAuth) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 || !a.permits(r.TLS.PeerCertificates[0]) {
			writeErr(w, http.StatusForbidden, "client identity not allowed")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// listenLoopback listens on addr after checking that its host is a loopback IP.
func listenLoopback(addr string) (net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, usageError(fmt.Sprintf("--listen %q: %v", addr, err))
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return nil, usageError(fmt.Sprintf("--listen %q: the oracle simulators bind to a loopback IP address only (127.0.0.1)", addr))
	}
	return net.Listen("tcp", addr)
}

// selfSigned makes a P-256 certificate for 127.0.0.1, ::1 and localhost, valid for 24 hours.
// The private key lives in memory only.
func selfSigned(now time.Time) (tls.Certificate, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	tpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "pcbd-oracle simulator"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key},
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), nil
}

// serveTLS serves handler on ln over HTTPS until ctx ends, then shuts down gracefully.
// The certificate (public part only) is written to <stateDir>/<name>-tls.crt.
func serveTLS(ctx context.Context, d deps, ln net.Listener, handler http.Handler, stateDir, name string, auth *clientAuth) error {
	cert, certPEM, err := selfSigned(d.now())
	if err != nil {
		return err
	}
	if err := sealed.WritePrivateFile(stateDir, name+"-tls.crt", certPEM, true); err != nil {
		return err
	}
	srv := &http.Server{
		Handler: auth.middleware(handler),
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12,
			ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: auth.pool},
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      writeTimeout, // a submit waits for endorsement, ordering and commit
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ServeTLS(ln, "", "") }()
	fmt.Fprintf(d.stdout, "%s oracle: listening on https://%s (certificate %s)\n", name, ln.Addr(), name+"-tls.crt")
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), writeTimeout+10*time.Second) // in-flight requests finish or time out first
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		return err
	}
	fmt.Fprintf(d.stdout, "%s oracle: stopped\n", name)
	return nil
}

// writeTimeout bounds one request; the Fabric submit timeouts (endorse 30 s, submit 15 s, commit 60 s by
// default) are cut short by the request context, and shutdown waits at least this long.
const writeTimeout = 60 * time.Second

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// decodeBody reads one JSON object of at most 4 KiB with no unknown fields.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	if dec.More() {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}
