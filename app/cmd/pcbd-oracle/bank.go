package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"time"

	"pcbd/internal/jws"
	"pcbd/internal/sealed"
)

const (
	bankIssuer     = "BankOracleMSP"
	bankKid        = "bank-es256-1"
	attestLifetime = 600 // exp = iat + 600 (report 8.2: signed, expiring attestations)
	maxAmount      = int64(1_000_000_000_000_000)
	keyFile        = "bank-es256.key.pem"
	pubFile        = "bank-es256.pub.pem"
)

var idRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// attestation is the JWS payload. It names no person: only tender, bidder IDs and amounts.
type attestation struct {
	jws.Claims
	TenderID   string `json:"tenderID"`
	BidderID   string `json:"bidderID,omitempty"`
	Amount     int64  `json:"amount"`
	ValidUntil int64  `json:"validUntil,omitempty"`
}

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
func newBank(l ledger, key *ecdsa.PrivateKey, logPath string, perfEndorsers []string, now func() time.Time) (*bank, error) {
	b := &bank{l: l, key: key, logPath: logPath, perfEndorsers: perfEndorsers, now: now, issued: map[string]bool{}}
	f, err := os.Open(logPath)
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
	case !idRe.MatchString(req.TenderID) || !idRe.MatchString(req.BidderID):
		writeErr(w, http.StatusBadRequest, "tenderID and bidderID must be 1-64 characters of A-Z a-z 0-9 . _ -")
		return
	case req.Amount <= 0 || req.Amount > maxAmount:
		writeErr(w, http.StatusBadRequest, "amount must be a positive whole number of BDT")
		return
	case req.ValidUntil <= 0:
		writeErr(w, http.StatusBadRequest, "validUntil must be a unix time")
		return
	}
	b.issue(w, "guarantee", "BG", guaranteeKey(req.TenderID, req.BidderID), attestation{
		TenderID: req.TenderID, BidderID: req.BidderID, Amount: req.Amount, ValidUntil: req.ValidUntil,
	}, func(chainRef string) error {
		_, err := b.l.Submit("RecordBidSecurity", req.TenderID, req.BidderID, chainRef,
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
	case !idRe.MatchString(req.TenderID):
		writeErr(w, http.StatusBadRequest, "tenderID must be 1-64 characters of A-Z a-z 0-9 . _ -")
		return
	case req.Amount <= 0 || req.Amount > maxAmount:
		writeErr(w, http.StatusBadRequest, "amount must be a positive whole number of BDT")
		return
	}
	b.issue(w, "performance", "PS", performanceKey(req.TenderID), attestation{TenderID: req.TenderID, Amount: req.Amount},
		func(chainRef string) error {
			args := []string{req.TenderID, chainRef, strconv.FormatInt(req.Amount, 10)}
			var err error
			if len(b.perfEndorsers) > 0 { // R14 writes the AWARD key: PE and BPPA and (CAG or ACC) must endorse
				_, err = b.l.SubmitWithOrgs(b.perfEndorsers, "RecordPerformanceSecurity", args...)
			} else {
				_, err = b.l.Submit("RecordPerformanceSecurity", args...)
			}
			return err
		})
}

// issue signs the attestation, submits it and, only when the transaction committed,
// remembers and logs it. A second request for the same key is refused with 409.
// The on-chain reference is "<serial>.<sha256 of the JWS>": the hash, not the document, goes on chain.
func (b *bank) issue(w http.ResponseWriter, kind, prefix, key string, att attestation, submit func(chainRef string) error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.issued[key] {
		writeErr(w, http.StatusConflict, "an attestation for this "+kind+" was already issued")
		return
	}
	jti, err := jws.NewJti()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "cannot create a nonce")
		return
	}
	seq := b.seq + 1
	ref := fmt.Sprintf("%s-%d", prefix, seq)
	iat := b.now().Unix()
	att.Claims = jws.Claims{Iss: bankIssuer, Sub: ref, Iat: iat, Exp: iat + attestLifetime, Jti: jti}
	token, err := jws.Sign(b.key, bankKid, att)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "cannot sign the attestation")
		return
	}
	sum := sha256.Sum256([]byte(token))
	chainRef := ref + "." + hex.EncodeToString(sum[:])
	if err := submit(chainRef); err != nil {
		writeErr(w, http.StatusBadGateway, "ledger refused: "+err.Error())
		return
	}
	b.seq = seq
	b.issued[key] = true
	e := logEntry{Seq: seq, Kind: kind, Ref: ref, ChainRef: chainRef, TenderID: att.TenderID, BidderID: att.BidderID,
		Amount: att.Amount, ValidUntil: att.ValidUntil, Iat: iat, JWS: token}
	if err := b.appendLog(e); err != nil {
		// The ledger already holds the record; say so rather than hide it.
		fmt.Fprintf(os.Stderr, "bank oracle: WARNING: %s is on the ledger but could not be logged: %v\n", ref, err)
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

// loadOrCreateKey returns the oracle's ES256 key from <dir>/bank-es256.key.pem (0600 in a 0700
// directory), generating it and the public key file on first use. The key is never printed.
func loadOrCreateKey(dir string) (*ecdsa.PrivateKey, error) {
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
		if gerr := writePub(dir, key); gerr != nil {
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
	return key, writePub(dir, key)
}

func writePub(dir string, key *ecdsa.PrivateKey) error {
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
	ln, err := listenLoopback(c.listen)
	if err != nil {
		return err
	}
	defer ln.Close()
	key, err := loadOrCreateKey(c.stateDir)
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
	b, err := newBank(l, key, *logPath, splitList(*perf), d.now)
	if err != nil {
		return err
	}
	return serveTLS(ctx, d, ln, b.handler(), c.stateDir, "bank")
}
