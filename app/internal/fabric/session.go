package fabric

import (
	"context"
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"encoding/asn1"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hyperledger/fabric-gateway/pkg/client"
	"github.com/hyperledger/fabric-gateway/pkg/hash"
	"github.com/hyperledger/fabric-gateway/pkg/identity"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

// Config holds everything a Session needs. The zero value is not usable; start
// from ConfigFromEnv.
type Config struct {
	NetworkDir string
	User       string // "org/name"

	Channel   string
	Chaincode string
	Contract  string // empty selects the chaincode's default contract

	// PeerEndpoint overrides the organisation table's host:port (TLS server name
	// verification still uses the peer's certificate host name).
	PeerEndpoint string

	EvaluateTimeout time.Duration
	EndorseTimeout  time.Duration
	SubmitTimeout   time.Duration
	CommitTimeout   time.Duration
}

// ConfigFromEnv returns the defaults from the implementation plan, overridden
// by PCBD_CHANNEL, PCBD_CHAINCODE, PCBD_CONTRACT, PCBD_PEER_ENDPOINT and
// PCBD_{EVALUATE,ENDORSE,SUBMIT,COMMIT}_TIMEOUT (Go durations, e.g. "30s").
// An unparsable or non-positive timeout is an error, not a silent default.
// NetworkDir and User are left for the caller.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	str := func(key, def string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return def
	}
	var errs []error
	dur := func(key string, def time.Duration) time.Duration {
		v := getenv(key)
		if v == "" {
			return def
		}
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("%s=%q is not a positive duration such as 30s", key, v))
			return def
		}
		return d
	}
	c := Config{
		Channel:         str("PCBD_CHANNEL", "procurement"),
		Chaincode:       str("PCBD_CHAINCODE", "procurechain"),
		Contract:        getenv("PCBD_CONTRACT"),
		PeerEndpoint:    getenv("PCBD_PEER_ENDPOINT"),
		EvaluateTimeout: dur("PCBD_EVALUATE_TIMEOUT", 10*time.Second),
		EndorseTimeout:  dur("PCBD_ENDORSE_TIMEOUT", 30*time.Second),
		SubmitTimeout:   dur("PCBD_SUBMIT_TIMEOUT", 15*time.Second),
		CommitTimeout:   dur("PCBD_COMMIT_TIMEOUT", 60*time.Second),
	}
	return c, errors.Join(errs...)
}

// Identity is a user's certificate and private key loaded from an MSP folder.
type Identity struct {
	Org  Org
	User string
	Cert *x509.Certificate
	key  crypto.PrivateKey
}

// LoadIdentity loads "org/name" from <networkDir>/organizations/... without
// touching the network. The private key stays inside the returned value.
func LoadIdentity(networkDir, user string) (*Identity, error) {
	org, name, err := ParseIdentity(user)
	if err != nil {
		return nil, err
	}
	cert, key, err := loadIdentityFiles(userMSPPath(networkDir, org, name))
	if err != nil {
		return nil, err
	}
	return &Identity{Org: org, User: name, Cert: cert, key: key}, nil
}

// Attribute returns a Fabric CA attribute (for example "bidderId") of the certificate.
func (id *Identity) Attribute(name string) (string, bool) { return CertAttribute(id.Cert, name) }

func firstFile(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return "", fmt.Errorf("no files in %s", dir)
	}
	if len(names) > 1 { // after a key rotation the old files may linger; guessing could sign with the wrong key
		sort.Strings(names)
		return "", fmt.Errorf("%d files in %s (%s): ambiguous after a rotation, remove the stale ones", len(names), dir, strings.Join(names, ", "))
	}
	return filepath.Join(dir, names[0]), nil
}

func loadIdentityFiles(mspDir string) (*x509.Certificate, crypto.PrivateKey, error) {
	hint := fmt.Sprintf("; has the user been enrolled (network.sh enroll)? expected MSP folder %s", mspDir)
	certPath, err := firstFile(filepath.Join(mspDir, "signcerts"))
	if err != nil {
		return nil, nil, fmt.Errorf("cannot find user certificate: %w%s", err, hint)
	}
	certPEM, err := os.ReadFile(certPath) // #nosec G304 -- file listed from the operator's own MSP signcerts dir
	if err != nil {
		return nil, nil, err
	}
	cert, err := identity.CertificateFromPEM(certPEM)
	if err != nil {
		return nil, nil, fmt.Errorf("bad certificate %s: %w", certPath, err)
	}
	keyPath, err := firstFile(filepath.Join(mspDir, "keystore"))
	if err != nil {
		return nil, nil, fmt.Errorf("cannot find user private key: %w%s", err, hint)
	}
	keyPEM, err := os.ReadFile(keyPath) // #nosec G304 -- file listed from the operator's own MSP keystore dir
	if err != nil {
		return nil, nil, err
	}
	key, err := identity.PrivateKeyFromPEM(keyPEM)
	if err != nil {
		return nil, nil, fmt.Errorf("bad private key %s: %w", keyPath, err)
	}
	return cert, key, nil
}

// oidFabricCAAttrs is the X.509 extension in which Fabric CA stores attributes.
var oidFabricCAAttrs = asn1.ObjectIdentifier{1, 2, 3, 4, 5, 6, 7, 8, 1}

// CertAttribute reads an attribute from the Fabric CA attribute extension.
func CertAttribute(cert *x509.Certificate, name string) (string, bool) {
	for _, ext := range cert.Extensions {
		if !ext.Id.Equal(oidFabricCAAttrs) {
			continue
		}
		var doc struct {
			Attrs map[string]string `json:"attrs"`
		}
		if json.Unmarshal(ext.Value, &doc) != nil {
			return "", false
		}
		v, ok := doc.Attrs[name]
		return v, ok
	}
	return "", false
}

// Session is a connection to the Fabric Gateway of one organisation's peer,
// acting as one user. Every call has its own context timeout.
type Session struct {
	cfg      Config
	id       *Identity
	conn     *grpc.ClientConn
	gw       *client.Gateway
	network  *client.Network
	contract *client.Contract
}

// Connect opens a session for user ("org/name") with defaults from the environment.
func Connect(networkDir, user string) (*Session, error) {
	cfg, err := ConfigFromEnv(os.Getenv)
	if err != nil {
		return nil, err
	}
	cfg.NetworkDir, cfg.User = networkDir, user
	return ConnectConfig(cfg)
}

// ConnectConfig opens a session with explicit settings. The gRPC connection is
// always TLS and verifies the peer against the org's TLS CA certificate.
func ConnectConfig(cfg Config) (*Session, error) {
	id, err := LoadIdentity(cfg.NetworkDir, cfg.User)
	if err != nil {
		return nil, err
	}
	gwOrg := gatewayOrg(id.Org)
	caPEM, err := os.ReadFile(peerTLSCAPath(cfg.NetworkDir, gwOrg))
	if err != nil {
		return nil, fmt.Errorf("cannot read peer TLS CA certificate: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("no valid certificate in the peer TLS CA file for %s", gwOrg.PeerHost)
	}
	endpoint := gwOrg.PeerEndpoint
	if cfg.PeerEndpoint != "" {
		endpoint = cfg.PeerEndpoint
	}
	creds := credentials.NewTLS(&tls.Config{RootCAs: pool, ServerName: gwOrg.PeerHost, MinVersion: tls.VersionTLS12})
	conn, err := grpc.NewClient(endpoint, grpc.WithTransportCredentials(creds))
	if err != nil {
		return nil, fmt.Errorf("cannot create connection to %s: %w", endpoint, err)
	}
	x509id, err := identity.NewX509Identity(id.Org.MSPID, id.Cert)
	if err != nil {
		conn.Close()
		return nil, err
	}
	sign, err := identity.NewPrivateKeySign(id.key)
	if err != nil {
		conn.Close()
		return nil, err
	}
	gw, err := client.Connect(x509id,
		client.WithSign(sign),
		client.WithHash(hash.SHA256),
		client.WithClientConnection(conn),
		client.WithEvaluateTimeout(cfg.EvaluateTimeout),
		client.WithEndorseTimeout(cfg.EndorseTimeout),
		client.WithSubmitTimeout(cfg.SubmitTimeout),
		client.WithCommitStatusTimeout(cfg.CommitTimeout),
	)
	if err != nil {
		conn.Close()
		return nil, err
	}
	network := gw.GetNetwork(cfg.Channel)
	contract := network.GetContract(cfg.Chaincode)
	if cfg.Contract != "" {
		contract = network.GetContractWithName(cfg.Chaincode, cfg.Contract)
	}
	return &Session{cfg: cfg, id: id, conn: conn, gw: gw, network: network, contract: contract}, nil
}

// Identity returns the user this session acts as.
func (s *Session) Identity() *Identity { return s.id }

// Close releases the gateway and then the gRPC connection (which this Session owns).
func (s *Session) Close() {
	if s.gw != nil {
		_ = s.gw.Close() // WithClientConnection means the gateway does not own the connection
	}
	if s.conn != nil {
		_ = s.conn.Close()
	}
}

// Evaluate runs a read-only function on one peer.
func (s *Session) Evaluate(fn string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.EvaluateTimeout)
	defer cancel()
	return s.contract.EvaluateWithContext(ctx, fn, client.WithArguments(args...))
}

// TxResult is a committed transaction: the chaincode's return value, its transaction ID and the block it is in.
type TxResult struct {
	Payload []byte
	TxID    string
	Block   uint64
}

// SubmitTx is SubmitIdempotent that also returns the transaction ID and block number (read conflicts are retried).
func (s *Session) SubmitTx(fn string, args ...string) (TxResult, error) {
	return s.submit(context.Background(), nil, fn, args, maxAttempts)
}

// Submit endorses, orders and waits for the commit of a transaction. The
// gateway chooses endorsers from the chaincode's endorsement policy.
func (s *Session) Submit(fn string, args ...string) ([]byte, error) {
	return payload(s.submit(context.Background(), nil, fn, args, 1))
}

// SubmitIdempotent is Submit for calls that are safe to repeat (RevealBid,
// RegisterOpeningKey, ...): on MVCC_READ_CONFLICT or PHANTOM_READ_CONFLICT the
// transaction is endorsed again, up to maxAttempts times with jittered backoff.
func (s *Session) SubmitIdempotent(fn string, args ...string) ([]byte, error) {
	return payload(s.submit(context.Background(), nil, fn, args, maxAttempts))
}

// SubmitContext is Submit bounded by ctx as well as by the configured timeouts: cancelling ctx
// abandons the wait (the transaction may still commit; the caller must re-read the ledger).
func (s *Session) SubmitContext(ctx context.Context, fn string, args ...string) ([]byte, error) {
	return payload(s.submit(ctx, nil, fn, args, 1))
}

// SubmitWithOrgsContext is SubmitWithOrgs bounded by ctx.
func (s *Session) SubmitWithOrgsContext(ctx context.Context, orgs []string, fn string, args ...string) ([]byte, error) {
	msps, err := resolveMSPs(orgs)
	if err != nil {
		return nil, err
	}
	return payload(s.submit(ctx, msps, fn, args, 1))
}

// SubmitWithOrgs forces the endorsing organisations (keys such as "lged" or MSP
// IDs); used to test key-level endorsement policies with too few endorsers.
func (s *Session) SubmitWithOrgs(orgs []string, fn string, args ...string) ([]byte, error) {
	msps, err := resolveMSPs(orgs)
	if err != nil {
		return nil, err
	}
	return payload(s.submit(context.Background(), msps, fn, args, 1))
}

func payload(r TxResult, err error) ([]byte, error) { return r.Payload, err }

const maxAttempts = 3

// backoff is the pause before retry number n (1-based): 100ms * 2^(n-1), jittered to 50-100%. A var for tests.
var backoff = func(n int) time.Duration {
	d := 100 * time.Millisecond << (n - 1)
	return d/2 + rand.N(d/2+1) // #nosec G404 -- retry jitter only spreads load; it protects no secret
}

func readConflict(err error) bool {
	var cf *CommitFailure
	return errors.As(err, &cf) && (cf.Code == peer.TxValidationCode_MVCC_READ_CONFLICT || cf.Code == peer.TxValidationCode_PHANTOM_READ_CONFLICT)
}

func (s *Session) submit(parent context.Context, msps []string, fn string, args []string, attempts int) (TxResult, error) {
	for n := 1; ; n++ {
		res, err := s.submitOnce(parent, msps, fn, args)
		if err == nil || n >= attempts || !readConflict(err) {
			return res, err
		}
		select {
		case <-parent.Done():
			return TxResult{}, parent.Err()
		case <-time.After(backoff(n)):
		}
	}
}

func (s *Session) submitOnce(parent context.Context, msps []string, fn string, args []string) (TxResult, error) {
	opts := []client.ProposalOption{client.WithArguments(args...)}
	if len(msps) > 0 {
		opts = append(opts, client.WithEndorsingOrganizations(msps...))
	}
	proposal, err := s.contract.NewProposal(fn, opts...)
	if err != nil {
		return TxResult{}, err
	}
	endorseCtx, cancel := context.WithTimeout(parent, s.cfg.EndorseTimeout)
	defer cancel()
	tx, err := proposal.EndorseWithContext(endorseCtx)
	if err != nil {
		return TxResult{}, err
	}
	submitCtx, cancel2 := context.WithTimeout(parent, s.cfg.SubmitTimeout)
	defer cancel2()
	commit, err := tx.SubmitWithContext(submitCtx)
	if err != nil {
		return TxResult{}, err
	}
	statusCtx, cancel3 := context.WithTimeout(parent, s.cfg.CommitTimeout)
	defer cancel3()
	st, err := commit.StatusWithContext(statusCtx)
	if err != nil {
		return TxResult{}, fmt.Errorf("transaction %s: no commit status (it may still commit; check before retrying): %w", commit.TransactionID(), err)
	}
	if !st.Successful {
		return TxResult{}, &CommitFailure{TxID: st.TransactionID, Code: st.Code}
	}
	return TxResult{Payload: tx.Result(), TxID: st.TransactionID, Block: st.BlockNumber}, nil
}

// Events streams chaincode events starting at startBlock until ctx is cancelled.
func (s *Session) Events(ctx context.Context, startBlock uint64) (<-chan *client.ChaincodeEvent, error) {
	return s.network.ChaincodeEvents(ctx, s.cfg.Chaincode, client.WithStartBlock(startBlock))
}
