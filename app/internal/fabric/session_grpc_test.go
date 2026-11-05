package fabric

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hyperledger/fabric-protos-go-apiv2/gateway"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
)

// fakeGateway is a minimal Fabric Gateway used to exercise the real TLS and
// signing path of Session without a peer.
type fakeGateway struct {
	gateway.UnimplementedGatewayServer
	mode string
	seen *gateway.EvaluateRequest
}

func (f *fakeGateway) Evaluate(ctx context.Context, req *gateway.EvaluateRequest) (*gateway.EvaluateResponse, error) {
	f.seen = req
	switch f.mode {
	case "hang":
		<-ctx.Done()
		return nil, ctx.Err()
	case "chaincode-error":
		st, _ := status.New(codes.Aborted, "evaluate failed").WithDetails(&gateway.ErrorDetail{MspId: "LGEDMSP", Message: "chaincode response 500, tender X not found"})
		return nil, st.Err()
	}
	return &gateway.EvaluateResponse{Result: &peer.Response{Status: 200, Payload: []byte(`{"status":"PUBLISHED"}`)}}, nil
}

func newCA(t *testing.T) (*x509.Certificate, *ecdsa.PrivateKey, []byte) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "tlsca"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return cert, key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// startFake builds a network directory for user lged/pe1 and starts a TLS gRPC
// server whose certificate is issued by the CA written to the peer's tls/ca.crt.
func startFake(t *testing.T, fg *fakeGateway, trustedCAFile []byte) (netDir, endpoint string) {
	t.Helper()
	ca, caKey, caPEM := newCA(t)
	if trustedCAFile == nil {
		trustedCAFile = caPEM
	}
	netDir = t.TempDir()
	org := Orgs["lged"]
	writeTestMSP(t, userMSPPath(netDir, org, "pe1"), `{"attrs":{"role":"PE_OFFICIAL"}}`)
	caPath := peerTLSCAPath(netDir, org)
	if err := os.MkdirAll(filepath.Dir(caPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(caPath, trustedCAFile, 0o644); err != nil {
		t.Fatal(err)
	}

	skey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	stpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: org.PeerHost}, DNSNames: []string{org.PeerHost},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	sder, err := x509.CreateCertificate(rand.Reader, stpl, ca, &skey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("cannot listen on loopback: ", err)
	}
	srv := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{sder}, PrivateKey: skey}}, MinVersion: tls.VersionTLS12})))
	gateway.RegisterGatewayServer(srv, fg)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return netDir, lis.Addr().String()
}

func testConfig(netDir, endpoint string) Config {
	c := ConfigFromEnv(func(string) string { return "" })
	c.NetworkDir, c.User, c.PeerEndpoint = netDir, "lged/pe1", endpoint
	return c
}

func TestSessionEvaluateOverTLS(t *testing.T) {
	fg := &fakeGateway{}
	netDir, ep := startFake(t, fg, nil)
	s, err := ConnectConfig(testConfig(netDir, ep))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.Evaluate("GetTender", "T1")
	if err != nil || string(got) != `{"status":"PUBLISHED"}` {
		t.Fatalf("got %q err %v", got, err)
	}
	if fg.seen.GetChannelId() != "procurement" || fg.seen.GetProposedTransaction() == nil {
		t.Fatalf("request %+v", fg.seen)
	}
	if s.Identity().Org.MSPID != "LGEDMSP" {
		t.Fatal("wrong identity")
	}
}

func TestSessionMapsChaincodeError(t *testing.T) {
	netDir, ep := startFake(t, &fakeGateway{mode: "chaincode-error"}, nil)
	s, err := ConnectConfig(testConfig(netDir, ep))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.Evaluate("GetTender", "X")
	if err == nil || !strings.Contains(ErrorMessage(err), "tender X not found") {
		t.Fatalf("err = %v / %q", err, ErrorMessage(err))
	}
}

func TestSessionEvaluateTimesOut(t *testing.T) {
	netDir, ep := startFake(t, &fakeGateway{mode: "hang"}, nil)
	cfg := testConfig(netDir, ep)
	cfg.EvaluateTimeout = 200 * time.Millisecond
	s, err := ConnectConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	start := time.Now()
	_, err = s.Evaluate("GetTender", "X")
	if err == nil || !strings.Contains(ErrorMessage(err), "timed out") {
		t.Fatalf("err = %v / %q", err, ErrorMessage(err))
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("timeout not enforced")
	}
}

func TestSessionRejectsUntrustedServer(t *testing.T) {
	_, _, otherCA := newCA(t)
	netDir, ep := startFake(t, &fakeGateway{}, otherCA)
	s, err := ConnectConfig(testConfig(netDir, ep))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Evaluate("GetTender", "X"); err == nil {
		t.Fatal("a server whose certificate is not issued by the peer TLS CA must be rejected")
	}
}

func TestSubmitWithOrgsRejectsUnknownOrg(t *testing.T) {
	netDir, ep := startFake(t, &fakeGateway{}, nil)
	s, err := ConnectConfig(testConfig(netDir, ep))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.SubmitWithOrgs([]string{"nope"}, "AmendTender"); err == nil || !strings.Contains(err.Error(), "unknown organisation") {
		t.Fatalf("err = %v", err)
	}
}

func TestConnectMissingTLSCA(t *testing.T) {
	netDir := t.TempDir()
	writeTestMSP(t, userMSPPath(netDir, Orgs["lged"], "pe1"), "")
	_, err := ConnectConfig(testConfig(netDir, "127.0.0.1:1"))
	if err == nil || !strings.Contains(err.Error(), "TLS CA") {
		t.Fatalf("err = %v", err)
	}
}
