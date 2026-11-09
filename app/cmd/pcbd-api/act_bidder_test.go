package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"pcbd/internal/sealed"
)

// openTender publishes a tender and lets the given identities read it the way the chain would answer them.
func openTender(t *testing.T, p *portal, gw *fakeGW, readers ...string) (id string, closing int64) {
	t.Helper()
	id = publishedTender(t, p, gw)
	args := gw.subs[len(gw.subs)-1].Args
	meta, _ := p.readMeta(id)
	closing = atoiMust(t, args[7])
	tj := fmt.Sprintf(`{"tenderID":%q,"title":"Road","status":"PUBLISHED","docHash":%q,"closingAt":%d,"openingAt":%d,"bidSecurityAmount":10000}`, id, args[3], closing, closing+20)
	for _, r := range readers {
		gw.data[r+"|GetTender|"+id] = tj
		gw.data[r+"|GetOpeningKey|"+id] = `{"sha256":"` + meta.KeyHash + `"}`
	}
	p.api.track("TenderPublished", []byte(`{"tenderID":"`+id+`"}`), strings.Repeat("e", 64), 3)
	return id, closing
}

func submitsOf(gw *fakeGW, fn string) []call {
	var out []call
	for _, c := range gw.subs {
		if c.Fn == fn {
			out = append(out, c)
		}
	}
	return out
}

func TestSealAndSubmitStoresSaltAndSubmitsCommitment(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id, _ := openTender(t, p, gw, "bppa/bidder1")
	if rec := p.act(t, "bppa/bidder1", "/act/bid/"+id, url.Values{"price": {"900000"}}); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body)
	}
	s := submitsOf(gw, "SubmitBid")
	if len(s) != 1 || s[0].Identity != "bppa/bidder1" || s[0].Args[0] != id || len(s[0].Args) != 3 {
		t.Fatalf("%+v", s)
	}
	dir, _ := p.secretDir("bppa-bidder1")
	sec, err := sealed.LoadSecret(dir, id, "B001")
	if err != nil || sec.Commitment != s[0].Args[1] || sec.PackageCID != s[0].Args[2] || sec.Price != 900000 || sec.Commitment != sealed.BidCommitment(id, "B001", 900000, sec.Salt) {
		t.Fatal(sec, err)
	}
	for _, c := range gw.subs {
		for _, a := range c.Args {
			if strings.Contains(a, "900000") || a == sec.Salt {
				t.Fatalf("price or salt in the clear in %+v", c)
			}
		}
	}
}

func TestBidDoubleSubmitRefused(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id, _ := openTender(t, p, gw, "bppa/bidder1")
	p.act(t, "bppa/bidder1", "/act/bid/"+id, url.Values{"price": {"900000"}})
	dir, _ := p.secretDir("bppa-bidder1")
	before, _ := os.ReadFile(secretFile(dir, id, "B001"))
	rec := p.act(t, "bppa/bidder1", "/act/bid/"+id, url.Values{"price": {"800000"}})
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "You already submitted a bid for "+id) {
		t.Fatal(rec.Code, rec.Body)
	}
	after, _ := os.ReadFile(secretFile(dir, id, "B001"))
	if len(submitsOf(gw, "SubmitBid")) != 1 || string(before) != string(after) {
		t.Fatal("second bid created or salt overwritten")
	}
}

func TestBidInvalidPriceAndRefusedSubmitAllowsRetry(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id, _ := openTender(t, p, gw, "bppa/bidder1")
	for _, bad := range []string{"1,000", "-5", "1e9", "99999999999999", ""} {
		if rec := p.act(t, "bppa/bidder1", "/act/bid/"+id, url.Values{"price": {bad}}); rec.Code != 400 {
			t.Errorf("%q: %d", bad, rec.Code)
		}
	}
	p.gw = failingFn{gw, "SubmitBid", status.Error(codes.Unknown, "bidding is closed")}
	if rec := p.act(t, "bppa/bidder1", "/act/bid/"+id, url.Values{"price": {"5"}}); rec.Code != 422 {
		t.Fatal(rec.Code)
	}
	p.gw = gw
	if rec := p.act(t, "bppa/bidder1", "/act/bid/"+id, url.Values{"price": {"5"}}); rec.Code != 303 {
		t.Fatal("a chaincode refusal must not leave a stored secret behind", rec.Code)
	}
	// an unknown outcome (gateway down) keeps the salt, so the possible bid stays revealable
	id2, _ := openTender(t, p, gw, "bppa/bidder1")
	p.gw = failingFn{gw, "SubmitBid", status.Error(codes.Unavailable, "dial tcp")}
	if rec := p.act(t, "bppa/bidder1", "/act/bid/"+id2, url.Values{"price": {"5"}}); rec.Code != 503 {
		t.Fatal(rec.Code)
	}
	dir, _ := p.secretDir("bppa-bidder1")
	if ok, _ := sealed.SecretExists(dir, id2, "B001"); !ok {
		t.Fatal("salt dropped although the submit outcome is unknown")
	}
}

func TestBidRefusesUnregisteredKey(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id, _ := openTender(t, p, gw, "bppa/bidder1")
	gw.data["bppa/bidder1|GetOpeningKey|"+id] = `{"sha256":"` + strings.Repeat("a", 64) + `"}`
	ms := p.ipfs.(*memStore)
	adds := ms.adds
	rec := p.act(t, "bppa/bidder1", "/act/bid/"+id, url.Values{"price": {"5"}})
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "is not the key registered on chain by BPPA") || ms.adds != adds || len(submitsOf(gw, "SubmitBid")) != 0 {
		t.Fatal(rec.Code, rec.Body)
	}
	if rec := p.act(t, "bppa/bidder1", "/act/bid/T-unknown", url.Values{"price": {"5"}}); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
}

func TestRevealUsesStoredSaltAfterRestart(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id, _ := openTender(t, p, gw, "bppa/bidder1")
	p.act(t, "bppa/bidder1", "/act/bid/"+id, url.Values{"price": {"900000"}})
	dir, _ := p.secretDir("bppa-bidder1")
	sec, _ := sealed.LoadSecret(dir, id, "B001")
	p2, err := newPortal(p.st, p.api, p.now) // a redeploy: new process, same state directory
	if err != nil {
		t.Fatal(err)
	}
	p2.gw, p2.ipfs, p2.ts = gw, p.ipfs, p.ts
	args := []string{id, "B001", "900000", sec.Salt}
	gw.data[gwKey("bppa/bidder1", "RevealBid", args)] = `"REVEALED"`
	rec := p2.act(t, "bppa/bidder1", "/act/reveal/"+id, nil)
	if rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body)
	}
	s := submitsOf(gw, "RevealBid")
	if len(s) != 1 || strings.Join(s[0].Args, "|") != strings.Join(args, "|") {
		t.Fatalf("%+v", s)
	}
	c := p2.login(t, "bppa/bidder1")
	_ = c
	if rec := p2.act(t, "bppa/bidder2", "/act/reveal/"+id, nil); rec.Code != 409 {
		t.Fatalf("no stored bid: %d", rec.Code)
	}
}

func TestRevealRefusesInconsistentSecret(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	dir, _ := p.secretDir("bppa-bidder1")
	if err := sealed.SaveSecret(dir, sealed.Secret{TenderID: "T1", BidderID: "B001", Price: 5, Salt: strings.Repeat("a", 64), Commitment: "tampered"}, false); err != nil {
		t.Fatal(err)
	}
	if rec := p.act(t, "bppa/bidder1", "/act/reveal/T1", nil); rec.Code != 409 || len(gw.subs) != 0 {
		t.Fatal(rec.Code)
	}
}

func TestComplaintHashesGrounds(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	if rec := p.act(t, "bppa/bidder1", "/act/complaint/T1", url.Values{"grounds": {"late"}}); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body)
	}
	s := gw.subs[0]
	if s.Fn != "FileComplaint" || s.Args[0] != "T1" || !strings.HasPrefix(s.Args[1], "C-B001-") || s.Args[2] != hashText("late") {
		t.Fatalf("%+v", s)
	}
	f := filepath.Join(p.st.root, "complaints", "T1", s.Args[1]+".txt")
	b, err := os.ReadFile(f)
	fi, _ := os.Stat(f)
	if err != nil || string(b) != "late" || fi.Mode().Perm() != 0o600 {
		t.Fatal(string(b), err, fi)
	}
	if rec := p.act(t, "bppa/bidder1", "/act/complaint/T1", url.Values{"grounds": {""}}); rec.Code != 400 {
		t.Fatal(rec.Code)
	}
}

func TestGuaranteeFlowRequestThenApprove(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id, closing := openTender(t, p, gw, "bppa/bidder1", "bb/bank1")
	gw.data["bppa/bidder1|GetBid|"+id+"|B001"] = `{"bidderID":"B001","status":"COMMITTED"}`
	if rec := p.act(t, "bppa/bidder1", "/act/guarantee-request/"+id, nil); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(p.st.root, "requests", id, "B001.json")); err != nil {
		t.Fatal("request file missing", err)
	}
	inbox := getAs(t, p.handler(), "/inbox", p.login(t, "bb/bank1")).Body.String()
	if !strings.Contains(inbox, "Approve bid guarantee for B001") {
		t.Fatal(inbox)
	}
	if b := getAs(t, p.handler(), "/act/guarantee-approve/"+id+"/B001", p.login(t, "bb/bank1")).Body.String(); !strings.Contains(b, "10000 BDT") {
		t.Fatal(b)
	}
	if rec := p.act(t, "bb/bank1", "/act/guarantee-approve/"+id+"/B001", nil); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body)
	}
	bank := p.bank.(*fakeBank)
	want := fmt.Sprintf("G|%s|B001|10000|%d", id, closing+121*20)
	if len(bank.calls) != 1 || bank.calls[0] != want {
		t.Fatalf("%v want %s", bank.calls, want)
	}
	if _, err := os.Stat(filepath.Join(p.st.root, "requests", id, "B001.json")); err == nil {
		t.Fatal("request file not removed")
	}
	done := getAs(t, p.handler(), "/done", p.login(t, "bb/bank1"))
	_ = done
	if rec := p.act(t, "bb/bank1", "/act/guarantee-approve/"+id+"/B001", nil); rec.Code != 409 {
		t.Fatalf("second approval: %d", rec.Code)
	}
	if rec := p.act(t, "bppa/bidder2", "/act/guarantee-request/"+id, nil); rec.Code != 409 {
		t.Fatalf("request without a bid: %d", rec.Code)
	}
}

func TestBankDownIs503(t *testing.T) {
	p, _, _ := newTestPortal(t)
	p.bank.(*fakeBank).err = errors.New("dial tcp 127.0.0.1:8091: connection refused")
	dir := filepath.Join(p.st.root, "requests", "T1")
	_ = os.MkdirAll(dir, 0o700)
	if err := p.st.writeJSON("requests/T1/B001.json", guaranteeRequest{TenderID: "T1", BidderID: "B001", Amount: 1, ValidUntil: 2}); err != nil {
		t.Fatal(err)
	}
	rec := p.act(t, "bb/bank1", "/act/guarantee-approve/T1/B001", nil)
	if rec.Code != 503 || strings.Contains(rec.Body.String(), "8091") {
		t.Fatal(rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(dir, "B001.json")); err != nil {
		t.Fatal("request must stay pending while the bank is down")
	}
	p.bank.(*fakeBank).err = &bankRefusal{"an attestation for this guarantee was already issued"}
	if rec := p.act(t, "bb/bank1", "/act/guarantee-approve/T1/B001", nil); rec.Code != 422 || !strings.Contains(rec.Body.String(), "already issued") {
		t.Fatal(rec.Code, rec.Body)
	}
}

func TestPerformanceDefaultsToTenPercent(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	gw.data["bb/bank1|GetTender|T1"] = `{"tenderID":"T1","winningPrice":900000}`
	if b := getAs(t, p.handler(), "/act/performance/T1", p.login(t, "bb/bank1")).Body.String(); !strings.Contains(b, `value="90000"`) {
		t.Fatal(b)
	}
	if rec := p.act(t, "bb/bank1", "/act/performance/T1", url.Values{"amount": {"90000"}}); rec.Code != 303 || p.bank.(*fakeBank).calls[0] != "P|T1|90000" {
		t.Fatal(rec.Code, p.bank.(*fakeBank).calls)
	}
	if rec := p.act(t, "bb/bank1", "/act/performance/T1", url.Values{"amount": {"9,000"}}); rec.Code != 400 {
		t.Fatal(rec.Code)
	}
}

func TestSimulateSubmitsThreeAndGuarantees(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id, closing := openTender(t, p, gw, "lged/pe1", "bppa/bidder3", "bppa/bidder4", "bppa/bidder5")
	if rec := p.act(t, "lged/pe1", "/act/simulate/"+id, nil); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body)
	}
	s := submitsOf(gw, "SubmitBid")
	if len(s) != 3 || s[0].Identity != "bppa/bidder3" || s[1].Identity != "bppa/bidder4" || s[2].Identity != "bppa/bidder5" {
		t.Fatalf("%+v", s)
	}
	for i, want := range []int64{950000, 1040000, 1090000} {
		dir, _ := p.secretDir("bppa-bidder" + strconv.Itoa(3+i))
		sec, err := sealed.LoadSecret(dir, id, "B00"+strconv.Itoa(3+i))
		if err != nil || sec.Price != want {
			t.Fatal(sec, err)
		}
	}
	bank := p.bank.(*fakeBank)
	if len(bank.calls) != 3 || bank.calls[0] != fmt.Sprintf("G|%s|B003|10000|%d", id, closing+121*20) {
		t.Fatal(bank.calls)
	}
	if rec := p.act(t, "lged/pe1", "/act/simulate/"+id, nil); rec.Code != 303 || len(submitsOf(gw, "SubmitBid")) != 3 || len(bank.calls) != 3 {
		t.Fatal("simulate must be idempotent", rec.Code)
	}
}

func TestSimulateRefusedAfterClosing(t *testing.T) {
	p, gw, _ := newTestPortal(t)
	id, closing := openTender(t, p, gw, "lged/pe1")
	p.now = func() time.Time { return time.Unix(closing, 0) }
	rec := p.act(t, "lged/pe1", "/act/simulate/"+id, nil)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "Bidding closed at") || len(submitsOf(gw, "SubmitBid")) != 0 {
		t.Fatal(rec.Code, rec.Body)
	}
	if rec := p.act(t, "lged/pe1", "/act/simulate/T-unknown", nil); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
}

func TestInfraErrorsAreGenericAndUserFacingErrorsAreNot(t *testing.T) {
	if _, k := classify(&infraError{errors.New("ipfs down")}); k != errUnavailable {
		t.Fatal()
	}
	var se *statusError
	if err := userFacing(errors.New("the document does not hash")); !errors.As(err, &se) || se.Code != 422 {
		t.Fatal(err)
	}
	if err := userFacing(&infraError{errors.New("x")}); errors.As(err, &se) {
		t.Fatal("infra error shown as refusal")
	}
	if err := userFacing(status.Error(codes.Unavailable, "x")); errors.As(err, &se) {
		t.Fatal("gRPC error shown as refusal")
	}
	st := infraStore{newMemStore()}
	if _, err := st.Cat("missing"); err == nil || !errors.As(err, new(*infraError)) {
		t.Fatal(err)
	}
}

// pki builds a CA, a server certificate for 127.0.0.1 and a client certificate, all written under dir.
func pki(t *testing.T, dir string) (caFile, certFile, keyFile string, server tls.Certificate, pool *x509.CertPool) {
	t.Helper()
	ca, caKey := newCert(t, nil, nil, true, false)
	srv, srvKey := newCert(t, ca, caKey, false, true)
	cli, cliKey := newCert(t, ca, caKey, false, false)
	write := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	der := func(c *x509.Certificate) []byte {
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
	}
	kb, _ := x509.MarshalPKCS8PrivateKey(cliKey)
	pool = x509.NewCertPool()
	pool.AddCert(ca)
	server = tls.Certificate{Certificate: [][]byte{srv.Raw}, PrivateKey: srvKey}
	return write("ca.pem", der(ca)), write("client.crt", der(cli)), write("client.key", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb})), server, pool
}

func newCert(t *testing.T, parent *x509.Certificate, parentKey *ecdsa.PrivateKey, isCA, server bool) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<40))
	tpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		BasicConstraintsValid: true, IsCA: isCA, KeyUsage: x509.KeyUsageDigitalSignature}
	if isCA {
		tpl.KeyUsage |= x509.KeyUsageCertSign
	} else if server {
		tpl.ExtKeyUsage, tpl.IPAddresses = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, []net.IP{net.ParseIP("127.0.0.1")}
	} else {
		tpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	}
	if parent == nil {
		parent, parentKey = tpl, key
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, parent, &key.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	return c, key
}

func TestBankClientMTLS(t *testing.T) {
	dir := t.TempDir()
	caFile, certFile, keyFile, serverCert, pool := pki(t, dir)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			TenderID string `json:"tenderID"`
			Amount   int64  `json:"amount"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/guarantees" && in.TenderID == "dup":
			w.WriteHeader(409)
			_, _ = w.Write([]byte(`{"error":"an attestation for this guarantee was already issued"}`))
		case r.URL.Path == "/guarantees":
			_, _ = w.Write([]byte(`{"ref":"BG-7","chainRef":"BG-7.abc","jws":"x","txStatus":"VALID"}`))
		case r.URL.Path == "/performance-securities":
			_, _ = w.Write([]byte(`{"ref":"PS-2","chainRef":"PS-2.abc","txStatus":"VALID"}`))
		default:
			w.WriteHeader(500)
		}
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{serverCert}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	defer srv.Close()
	b := &bankClient{url: srv.URL, caFile: caFile, certFile: certFile, keyFile: keyFile}
	r, err := b.Guarantee("T1", "B001", 10000, 99)
	if err != nil || r.Ref != "BG-7" || r.ChainRef != "BG-7.abc" || r.TxStatus != "VALID" {
		t.Fatal(r, err)
	}
	if r, err := b.Performance("T1", 5); err != nil || r.Ref != "PS-2" {
		t.Fatal(r, err)
	}
	_, err = b.Guarantee("dup", "B001", 1, 1)
	var br *bankRefusal
	if !errors.As(err, &br) || !strings.Contains(err.Error(), "already issued") {
		t.Fatal(err)
	}
	if m, k := classify(err); k != errChaincode || !strings.Contains(m, "already issued") {
		t.Fatal(m, k)
	}
	// a client certificate the server does not trust, a missing CA, and a dead server are all outages, not refusals
	otherCA, otherCert, otherKey, _, _ := pki(t, t.TempDir())
	for name, c := range map[string]*bankClient{
		"untrusted client": {srv.URL, caFile, otherCert, otherKey},
		"wrong CA":         {srv.URL, otherCA, certFile, keyFile},
		"no CA file":       {srv.URL, filepath.Join(dir, "none"), certFile, keyFile},
		"no key":           {srv.URL, caFile, certFile, filepath.Join(dir, "none")},
		"dead":             {"https://127.0.0.1:1", caFile, certFile, keyFile},
	} {
		if _, err := c.Guarantee("T1", "B001", 1, 1); err == nil || errors.As(err, &br) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// the CA file is re-read on every call: a new oracle certificate needs no portal restart
	if err := os.WriteFile(caFile, []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Guarantee("T1", "B001", 1, 1); err == nil {
		t.Fatal("CA file not re-read")
	}
}
