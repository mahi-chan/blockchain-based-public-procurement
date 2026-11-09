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
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hyperledger/fabric-protos-go-apiv2/common"
	"github.com/hyperledger/fabric-protos-go-apiv2/gateway"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// fakeGateway is a minimal Fabric Gateway used to exercise the real TLS and
// signing path of Session without a peer.
type fakeGateway struct {
	gateway.UnimplementedGatewayServer
	mode      string
	seen      *gateway.EvaluateRequest
	endorsed  *gateway.EndorseRequest
	submitted bool
	conflicts int // the first N commit statuses are MVCC_READ_CONFLICT
	endorses  int
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// envelope builds the smallest endorsed-transaction envelope the client can parse.
func envelope(channel string, result []byte) *common.Envelope {
	ca := must(proto.Marshal(&peer.ChaincodeAction{Response: &peer.Response{Status: 200, Payload: result}}))
	prp := must(proto.Marshal(&peer.ProposalResponsePayload{Extension: ca}))
	cap := must(proto.Marshal(&peer.ChaincodeActionPayload{Action: &peer.ChaincodeEndorsedAction{ProposalResponsePayload: prp}}))
	tx := must(proto.Marshal(&peer.Transaction{Actions: []*peer.TransactionAction{{Payload: cap}}}))
	ch := must(proto.Marshal(&common.ChannelHeader{ChannelId: channel}))
	pl := must(proto.Marshal(&common.Payload{Header: &common.Header{ChannelHeader: ch}, Data: tx}))
	return &common.Envelope{Payload: pl}
}

func (f *fakeGateway) Endorse(ctx context.Context, req *gateway.EndorseRequest) (*gateway.EndorseResponse, error) {
	f.endorsed = req
	f.endorses++
	if f.mode == "endorse-error" {
		st, _ := status.New(codes.Aborted, "failed to endorse").WithDetails(&gateway.ErrorDetail{MspId: "BCCMSP", Message: "chaincode response 500, tender is closed"})
		return nil, st.Err()
	}
	return &gateway.EndorseResponse{PreparedTransaction: envelope(req.GetChannelId(), []byte("REVEALED"))}, nil
}

func (f *fakeGateway) Submit(ctx context.Context, req *gateway.SubmitRequest) (*gateway.SubmitResponse, error) {
	f.submitted = true
	return &gateway.SubmitResponse{}, nil
}

func (f *fakeGateway) CommitStatus(ctx context.Context, req *gateway.SignedCommitStatusRequest) (*gateway.CommitStatusResponse, error) {
	if f.mode == "commit-hang" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if f.conflicts > 0 {
		f.conflicts--
		return &gateway.CommitStatusResponse{Result: peer.TxValidationCode_MVCC_READ_CONFLICT, BlockNumber: 7}, nil
	}
	if f.mode == "commit-fail" {
		return &gateway.CommitStatusResponse{Result: peer.TxValidationCode_ENDORSEMENT_POLICY_FAILURE, BlockNumber: 7}, nil
	}
	return &gateway.CommitStatusResponse{Result: peer.TxValidationCode_VALID, BlockNumber: 7}, nil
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
	c, err := ConfigFromEnv(func(string) string { return "" })
	if err != nil {
		panic(err)
	}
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

func connectFake(t *testing.T, fg *fakeGateway) *Session {
	t.Helper()
	netDir, ep := startFake(t, fg, nil)
	s, err := ConnectConfig(testConfig(netDir, ep))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestSessionSubmitSuccess(t *testing.T) {
	fg := &fakeGateway{}
	s := connectFake(t, fg)
	got, err := s.Submit("RevealBid", "T", "B001", "5", "salt")
	if err != nil || string(got) != "REVEALED" {
		t.Fatalf("got %q err %v", got, err)
	}
	if !fg.submitted {
		t.Fatal("transaction was not sent to the orderer")
	}
	if len(fg.endorsed.GetEndorsingOrganizations()) != 0 {
		t.Fatalf("unexpected forced endorsers %v", fg.endorsed.GetEndorsingOrganizations())
	}
}

func TestSessionSubmitWithOrgsForcesEndorsers(t *testing.T) {
	fg := &fakeGateway{}
	s := connectFake(t, fg)
	if _, err := s.SubmitWithOrgs([]string{"lged", "bppa", "BCCMSP"}, "AmendTender", "T"); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(fg.endorsed.GetEndorsingOrganizations(), ",")
	if got != "LGEDMSP,BPPAMSP,BCCMSP" {
		t.Fatalf("endorsing orgs = %q", got)
	}
}

func TestSessionSubmitCommitFailure(t *testing.T) {
	s := connectFake(t, &fakeGateway{mode: "commit-fail"})
	_, err := s.Submit("AmendTender", "T")
	var cf *CommitFailure
	if !errors.As(err, &cf) || cf.Code != peer.TxValidationCode_ENDORSEMENT_POLICY_FAILURE {
		t.Fatalf("err = %v", err)
	}
	if msg := ErrorMessage(err); !strings.Contains(msg, "ENDORSEMENT_POLICY_FAILURE") {
		t.Fatalf("msg = %q", msg)
	}
}

func TestSessionSubmitEndorseError(t *testing.T) {
	fg := &fakeGateway{mode: "endorse-error"}
	s := connectFake(t, fg)
	_, err := s.Submit("CloseTender", "T")
	if err == nil || !strings.Contains(ErrorMessage(err), "tender is closed") {
		t.Fatalf("err = %v / %q", err, ErrorMessage(err))
	}
	if fg.submitted {
		t.Fatal("a failed endorsement must not be submitted")
	}
}

func TestSessionCloseClosesConnection(t *testing.T) {
	netDir, ep := startFake(t, &fakeGateway{}, nil)
	s, err := ConnectConfig(testConfig(netDir, ep))
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if st := s.conn.GetState().String(); st != "SHUTDOWN" {
		t.Fatalf("connection state after Close = %s", st)
	}
}

func fastBackoff(t *testing.T) {
	old := backoff
	backoff = func(int) time.Duration { return time.Millisecond }
	t.Cleanup(func() { backoff = old })
}

func TestSubmitIdempotentRetriesReadConflict(t *testing.T) {
	fastBackoff(t)
	fg := &fakeGateway{conflicts: 2}
	s := connectFake(t, fg)
	got, err := s.SubmitIdempotent("RevealBid", "T", "B001", "5", "salt")
	if err != nil || string(got) != "REVEALED" {
		t.Fatalf("got %q err %v", got, err)
	}
	if fg.endorses != 3 {
		t.Fatalf("endorsed %d times, want 3 (re-endorsed on each attempt)", fg.endorses)
	}
}

func TestSubmitTxReturnsTxIDAndBlock(t *testing.T) {
	s := connectFake(t, &fakeGateway{})
	res, err := s.SubmitTx("Fn", "a")
	if err != nil || string(res.Payload) != "REVEALED" || res.Block != 7 || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(res.TxID) {
		t.Fatal(res, err)
	}
}

func TestSubmitTxRetriesReadConflict(t *testing.T) {
	fastBackoff(t)
	fg := &fakeGateway{conflicts: 1}
	s := connectFake(t, fg)
	if _, err := s.SubmitTx("Fn", "a"); err != nil || fg.endorses != 2 {
		t.Fatalf("err %v after %d endorsements", err, fg.endorses)
	}
}

func TestSubmitIdempotentGivesUpAfterThreeAttempts(t *testing.T) {
	fastBackoff(t)
	fg := &fakeGateway{conflicts: 10}
	s := connectFake(t, fg)
	_, err := s.SubmitIdempotent("RevealBid", "T", "B001", "5", "salt")
	if !readConflict(err) || fg.endorses != 3 {
		t.Fatalf("err = %v after %d attempts", err, fg.endorses)
	}
	if msg := ErrorMessage(err); !strings.Contains(msg, "MVCC_READ_CONFLICT") || !strings.Contains(msg, "safe to retry") {
		t.Fatalf("msg = %q", msg)
	}
}

func TestPlainSubmitDoesNotRetry(t *testing.T) {
	fastBackoff(t)
	fg := &fakeGateway{conflicts: 1}
	s := connectFake(t, fg)
	if _, err := s.Submit("AmendTender", "T"); !readConflict(err) || fg.endorses != 1 {
		t.Fatalf("err = %v after %d attempts", err, fg.endorses)
	}
}

func TestSubmitCommitTimeoutNamesTxID(t *testing.T) {
	netDir, ep := startFake(t, &fakeGateway{mode: "commit-hang"}, nil)
	cfg := testConfig(netDir, ep)
	cfg.CommitTimeout = 100 * time.Millisecond
	s, err := ConnectConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	_, err = s.Submit("AmendTender", "T")
	if err == nil || !strings.Contains(err.Error(), "transaction ") || !strings.Contains(ErrorMessage(err), "timed out") {
		t.Fatalf("err = %v / %q", err, ErrorMessage(err))
	}
}

func TestSessionSubmitContextRunsAndHonoursCancellation(t *testing.T) {
	fg := &fakeGateway{}
	s := connectFake(t, fg)
	if got, err := s.SubmitContext(context.Background(), "RevealBid", "T"); err != nil || string(got) != "REVEALED" {
		t.Fatalf("got %q err %v", got, err)
	}
	if _, err := s.SubmitWithOrgsContext(context.Background(), []string{"lged", "bppa"}, "AmendTender", "T"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(fg.endorsed.GetEndorsingOrganizations(), ","); got != "LGEDMSP,BPPAMSP" {
		t.Fatalf("endorsing orgs = %q", got)
	}
	if _, err := s.SubmitWithOrgsContext(context.Background(), []string{"nowhere"}, "AmendTender", "T"); err == nil {
		t.Fatal("unknown org accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.SubmitContext(ctx, "RevealBid", "T"); err == nil {
		t.Fatal("a cancelled context still submitted")
	}
}
