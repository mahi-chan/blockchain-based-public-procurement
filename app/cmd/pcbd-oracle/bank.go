package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"pcbd/internal/jws"
	"pcbd/internal/sealed"
)

const (
	maxAmount = int64(1_000_000_000_000_000)
)

// logEntry is one line of the attestation log (JSON Lines).
type logEntry struct {
	Seq        int    `json:"seq"`
	Kind       string `json:"kind"` // guarantee | performance
	Ref        string `json:"ref"`
	ChainRef   string `json:"chainRef"`
	TenderID   string `json:"tenderID"`
	BidderID   string `json:"bidderID,omitempty"`
	Amount     int64  `json:"amount"`
	ValidUntil int64  `json:"validUntil,omitempty"`
	Iat        int64  `json:"iat"`
	JWS        string `json:"jws"`
}

type bank struct {
	l             ledger
	key           *ecdsa.PrivateKey
	logPath       string
	attDir        string // one 0600 file per issued JWS, kept for later verification (pcbd verify-attestation)
	perfEndorsers []string
	now           func() time.Time

	mu     sync.Mutex // one issue at a time: the simulator is not a throughput target
	seq    int
	issued map[string]bool
}

func guaranteeKey(tender, bidder string) string { return "G|" + tender + "|" + bidder }
func performanceKey(tender string) string       { return "P|" + tender }

// newBank loads the attestation log so that references stay unique and duplicates stay
// refused across restarts.
func newBank(l ledger, key *ecdsa.PrivateKey, logPath, attDir string, perfEndorsers []string, now func() time.Time) (*bank, error) {
	b := &bank{l: l, key: key, logPath: logPath, attDir: attDir, perfEndorsers: perfEndorsers, now: now, issued: map[string]bool{}}
	f, err := os.Open(logPath) // #nosec G304 -- attestation log inside the oracle's own 0700 state dir
	if errors.Is(err, fs.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for n := 1; sc.Scan(); n++ {
		var e logEntry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("attestation log %s line %d is not valid: %w", logPath, n, err)
		}
		if e.Seq > b.seq {
			b.seq = e.Seq
		}
		if e.Kind == "guarantee" {
			b.issued[guaranteeKey(e.TenderID, e.BidderID)] = true
		} else {
			b.issued[performanceKey(e.TenderID)] = true
		}
	}
	return b, sc.Err()
}

func (b *bank) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /guarantees", b.guarantee)
	mux.HandleFunc("POST /performance-securities", b.performance)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	return mux
}

func (b *bank) guarantee(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TenderID   string `json:"tenderID"`
		BidderID   string `json:"bidderID"`
		Amount     int64  `json:"amount"`
		ValidUntil int64  `json:"validUntil"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	switch {
	case !validID(req.TenderID) || !validID(req.BidderID):
		writeErr(w, http.StatusBadRequest, "tenderID and bidderID must be 1-128 characters, no '|' and no control characters")
		return
	case req.Amount <= 0 || req.Amount > maxAmount:
		writeErr(w, http.StatusBadRequest, "amount must be a positive whole number of BDT")
		return
	case req.ValidUntil <= 0:
		writeErr(w, http.StatusBadRequest, "validUntil must be a unix time")
		return
	}
	b.issue(w, r, "guarantee", "BG", guaranteeKey(req.TenderID, req.BidderID), jws.Attestation{
		TenderID: req.TenderID, BidderID: req.BidderID, Amount: req.Amount, ValidUntil: req.ValidUntil,
	}, func() (string, error) {
		return b.ledgerRef("GetBid", "securityRef", "securityVerified", req.TenderID, req.BidderID)
	},
		func(ctx context.Context, chainRef string) error {
			_, err := b.l.SubmitContext(ctx, "RecordBidSecurity", req.TenderID, req.BidderID, chainRef,
				strconv.FormatInt(req.Amount, 10), strconv.FormatInt(req.ValidUntil, 10))
			return err
		})
}

func (b *bank) performance(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TenderID string `json:"tenderID"`
		Amount   int64  `json:"amount"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	switch {
	case !validID(req.TenderID):
		writeErr(w, http.StatusBadRequest, "tenderID must be 1-128 characters, no '|' and no control characters")
		return
	case req.Amount <= 0 || req.Amount > maxAmount:
		writeErr(w, http.StatusBadRequest, "amount must be a positive whole number of BDT")
		return
	}
	b.issue(w, r, "performance", "PS", performanceKey(req.TenderID), jws.Attestation{TenderID: req.TenderID, Amount: req.Amount},
		func() (string, error) { return b.ledgerRef("GetTender", "performanceSecurityRef", "", req.TenderID) },
		func(ctx context.Context, chainRef string) error {
			args := []string{req.TenderID, chainRef, strconv.FormatInt(req.Amount, 10)}
			var err error
			if len(b.perfEndorsers) > 0 { // R14 writes the AWARD key: PE and BPPA and (CAG or ACC) must endorse
				_, err = b.l.SubmitWithOrgsContext(ctx, b.perfEndorsers, "RecordPerformanceSecurity", args...)
			} else {
				_, err = b.l.SubmitContext(ctx, "RecordPerformanceSecurity", args...)
			}
			return err
		})
}

// ledgerRef reads one string field of a query result; "" means nothing recorded yet. With a gate
// field the reference only counts while that boolean field is true (a bid's securityRef survives
// AmendTender, which resets securityVerified).
func (b *bank) ledgerRef(fn, field, gate string, args ...string) (string, error) {
	res, err := b.l.Evaluate(fn, args...)
	if err != nil {
		return "", err
	}
	var m map[string]any
	if err := json.Unmarshal(res, &m); err != nil {
		return "", fmt.Errorf("unexpected %s response: %w", fn, err)
	}
	if ok, _ := m[gate].(bool); gate != "" && !ok {
		return "", nil
	}
	ref, _ := m[field].(string)
	return ref, nil
}

// issue signs the attestation, stores the JWS, submits and, once the transaction is on the ledger,
// remembers and logs it. A second request for the same key is refused with 409, also when only the
// ledger (not this process's log) knows the earlier one. If a submit fails ambiguously (timeout, peer
// down) the ledger is read again: a record carrying our reference counts as success.
// The on-chain reference is "<serial>.<sha256 of the JWS>": the hash, not the document, goes on chain.
func (b *bank) issue(w http.ResponseWriter, r *http.Request, kind, prefix, key string, att jws.Attestation,
	recorded func() (string, error), submit func(ctx context.Context, chainRef string) error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// A guarantee is "already recorded" only while the ledger bid is securityVerified, so the issued
	// log must not block a re-issue after AmendTender or withdraw/resubmit.
	if kind != "guarantee" && b.issued[key] {
		writeErr(w, http.StatusConflict, "an attestation for this "+kind+" was already issued")
		return
	}
	existing, err := recorded()
	if err != nil {
		writeErr(w, http.StatusBadGateway, "cannot read the ledger: "+err.Error())
		return
	}
	if existing != "" {
		b.issued[key] = true
		writeJSON(w, http.StatusConflict, map[string]string{"error": "the ledger already holds a " + kind + " attestation", "existing": existing})
		return
	}
	jti, err := jws.NewJti()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "cannot create a nonce")
		return
	}
	seq := b.seq + 1
	b.seq = seq // a serial is never reused, even if this attempt fails ambiguously (its JWS file may exist)
	ref := fmt.Sprintf("%s-%d", prefix, seq)
	iat := b.now().Unix()
	att.Claims = jws.Claims{Iss: jws.BankIssuer, Sub: ref, Iat: iat, Exp: iat + jws.Lifetime, Jti: jti}
	token, err := jws.Sign(b.key, jws.BankKid, att)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "cannot sign the attestation")
		return
	}
	chainRef := jws.ChainRef(ref, token)
	file := ref + ".jws"
	if err := sealed.WritePrivateFile(b.attDir, file, []byte(token), false); err != nil {
		writeErr(w, http.StatusInternalServerError, "cannot store the attestation: "+err.Error())
		return
	}
	if err := submit(r.Context(), chainRef); err != nil {
		if got, rerr := recorded(); rerr != nil || got != chainRef {
			if rerr == nil { // definitely not on the ledger: the stored JWS is an orphan
				_ = os.Remove(filepath.Join(b.attDir, file))
				b.seq = seq - 1 // nothing exists under this serial: safe to hand it out again
			}
			writeErr(w, http.StatusBadGateway, "ledger refused: "+err.Error())
			return
		}
	}
	b.issued[key] = true
	e := logEntry{Seq: seq, Kind: kind, Ref: ref, ChainRef: chainRef, TenderID: att.TenderID, BidderID: att.BidderID,
		Amount: att.Amount, ValidUntil: att.ValidUntil, Iat: iat, JWS: token}
	if err := b.appendLog(e); err != nil {
		// The ledger holds the record and the JWS file exists; the request still fails so that nothing
		// is reported as success without its log line. A retry gets 409 with the existing reference.
		writeErr(w, http.StatusInternalServerError, ref+" is on the ledger but the attestation log failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"ref": ref, "chainRef": chainRef, "jws": token, "txStatus": "VALID"})
}

func (b *bank) appendLog(e logEntry) error {
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(b.logPath, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(append(line, '\n'))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// keyNames returns the private and public key file names of an oracle ("bank" or "ibas").
func keyNames(name string) (priv, pub string) {
	return name + "-es256.key.pem", name + "-es256.pub.pem"
}

// loadOrCreateKey returns the oracle's ES256 key from <dir>/<name>-es256.key.pem (0600 in a 0700
// directory), generating it and the public key file on first use. The key is never printed.
func loadOrCreateKey(dir, name string) (*ecdsa.PrivateKey, error) {
	keyFile, pubFile := keyNames(name)
	path := filepath.Join(dir, keyFile)
	data, err := sealed.ReadPrivateFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		key, gerr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if gerr != nil {
			return nil, gerr
		}
		der, gerr := x509.MarshalPKCS8PrivateKey(key)
		if gerr != nil {
			return nil, gerr
		}
		if gerr := sealed.WritePrivateFile(dir, keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), false); gerr != nil {
			return nil, gerr
		}
		if gerr := writePub(dir, pubFile, key); gerr != nil {
			return nil, gerr
		}
		return key, nil
	}
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(data)
	if blk == nil {
		return nil, fmt.Errorf("%s is not a PEM file", path)
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	key, ok := k.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, fmt.Errorf("%s is not a P-256 key", path)
	}
	return key, writePub(dir, pubFile, key)
}

func writePub(dir, pubFile string, key *ecdsa.PrivateKey) error {
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return err
	}
	return sealed.WritePrivateFile(dir, pubFile, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), true)
}

func runBank(ctx context.Context, args []string, d deps) error {
	fs, c := newFlags("bank", d, "127.0.0.1:8091", "bb/bank1")
	logPath := fs.String("log", "", "")
	perf := fs.String("perf-endorsers", "", "")
	if err := parse(fs, args); err != nil {
		return err
	}
	auth, err := loadClientAuth(c.clientCA, c.allowClient)
	if err != nil {
		return err
	}
	ln, err := listenLoopback(c.listen)
	if err != nil {
		return err
	}
	defer ln.Close()
	key, err := loadOrCreateKey(c.stateDir, "bank")
	if err != nil {
		return err
	}
	if *logPath == "" {
		*logPath = filepath.Join(c.stateDir, "attestations.jsonl")
	}
	l, _, err := d.connect(c.network, c.as)
	if err != nil {
		return err
	}
	defer l.Close()
	b, err := newBank(l, key, *logPath, filepath.Join(c.stateDir, "attestations"), splitList(*perf), d.now)
	if err != nil {
		return err
	}
	return serveTLS(ctx, d, ln, b.handler(), c.stateDir, "bank", auth)
}
