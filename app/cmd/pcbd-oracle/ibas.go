package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pcbd/internal/fabric"
	"pcbd/internal/jws"
	"pcbd/internal/sealed"
)

const (
	eventPaymentRequested = "PaymentRequested"
	statusApproved        = "APPROVED"
	statusPaid            = "PAID"
	retryDelay            = 2 * time.Second
	maxAttempts           = 5                      // reads and submits per event before the stream is restarted
	backoffBase           = 500 * time.Millisecond // doubles per attempt: 0.5 s, 1 s, 2 s, 4 s
	deadLetterAfter       = 10                     // consecutive failed rounds (of maxAttempts each) on one event
)

type ibas struct {
	l      ledger
	src    eventSource
	key    *ecdsa.PrivateKey
	attDir string // one 0600 file per signed payment advice
	dlDir  string // dead-letter files of events that kept failing
	fails  map[string]int
	now    func() time.Time
	delay  time.Duration
	start  uint64
	out    func(format string, args ...any) // one log line, newline added
	sleep  func(ctx context.Context, d time.Duration)
	paid   atomic.Int64
	mu     sync.Mutex
	handed map[string]bool // milestones already paid or seen as paid by this process

	cursorDir string // state dir holding the last fully processed block; "" = not persisted
	saved     uint64
}

const cursorFile = "ibas-last-block"

// loadCursor returns the block to resume from (last fully processed + 1), or 0 if none is saved.
func loadCursor(dir string) uint64 {
	data, err := sealed.ReadPrivateFile(filepath.Join(dir, cursorFile))
	if err != nil {
		return 0
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return 0
	}
	return n + 1
}

// saveCursor records that every event before block is done. Replays after a crash are harmless.
func (i *ibas) saveCursor(block uint64) {
	if i.cursorDir == "" || block == 0 || (i.saved != 0 && block-1 <= i.saved) {
		return
	}
	if err := sealed.WritePrivateFile(i.cursorDir, cursorFile, []byte(strconv.FormatUint(block-1, 10)), true); err != nil {
		i.out("ibas: cannot save the block cursor: %v", err)
		return
	}
	i.saved = block - 1
}

// notApproved reports whether a submit failed because the chaincode saw the milestone not APPROVED,
// read from the gateway's error details.
func notApproved(err error) bool {
	return strings.Contains(fabric.ErrorMessage(err), statusApproved+" required")
}

func newIbas(l ledger, src eventSource, key *ecdsa.PrivateKey, attDir, dlDir string, delay time.Duration, start uint64, out func(string, ...any)) *ibas {
	return &ibas{l: l, src: src, key: key, attDir: attDir, dlDir: dlDir, fails: map[string]int{}, now: time.Now, delay: delay, start: start, out: out, sleep: sleepCtx, handed: map[string]bool{}}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	if d <= 0 {
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// run follows the PaymentRequested events from block start until ctx ends. A dropped stream, or an
// event that still fails after its retries, is resubscribed from that event's block; replayed events
// are harmless because handle checks the milestone status on the ledger before it submits.
func (i *ibas) run(ctx context.Context) {
	i.retryDeadLetters(ctx)
	next := i.start
	for ctx.Err() == nil {
		ch, err := i.src.Events(ctx, next)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			i.out("ibas: cannot subscribe to events from block %d: %v", next, err)
			i.sleep(ctx, retryDelay)
			continue
		}
		i.consume(ctx, ch, &next)
		if ctx.Err() == nil {
			i.out("ibas: event stream closed, resubscribing from block %d", next)
			i.sleep(ctx, retryDelay)
		}
	}
}

func (i *ibas) consume(ctx context.Context, ch <-chan event, next *uint64) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if ev.Block > *next {
				*next = ev.Block
			}
			i.saveCursor(ev.Block) // all events of earlier blocks are done
			if err := i.handle(ctx, ev); err != nil {
				var ef *eventFailure
				if !errors.As(err, &ef) {
					return
				}
				i.fails[ef.Key]++
				if i.fails[ef.Key] >= deadLetterAfter {
					// Poison event: park it and go on, so that later payments are not blocked behind it.
					if i.deadLetter(ef, ev.Block) {
						continue
					}
					*next = ev.Block // not parked: never move past an unrecorded payment
					return
				}
				*next = ev.Block // come back to this event
				i.out("ibas: giving up on the event of block %d for now (round %d of %d): %v", ev.Block, i.fails[ef.Key], deadLetterAfter, err)
				return
			}
		}
	}
}

// eventFailure is a handle error that is worth retrying; Key identifies the milestone.
type eventFailure struct {
	Key    string
	Tender string
	N      int
	Err    error
}

func (e *eventFailure) Error() string { return e.Err.Error() }
func (e *eventFailure) Unwrap() error { return e.Err }

type deadLetter struct {
	TenderID string `json:"tenderID"`
	N        int    `json:"n"`
	Block    uint64 `json:"block"`
	Error    string `json:"error"`
	At       int64  `json:"at"`
}

func (i *ibas) deadLetterName(tender string, n int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d", tender, n)))
	return "dl-" + hex.EncodeToString(sum[:8]) + ".json"
}

// deadLetter parks a poison event in a 0600 file; false means it could not be parked and must keep retrying.
func (i *ibas) deadLetter(ef *eventFailure, block uint64) bool {
	data, _ := json.Marshal(deadLetter{TenderID: ef.Tender, N: ef.N, Block: block, Error: ef.Err.Error(), At: i.now().Unix()})
	if err := sealed.WritePrivateFile(i.dlDir, i.deadLetterName(ef.Tender, ef.N), data, true); err != nil {
		i.out("ibas: DEAD LETTER: %s milestone %d failed %d rounds (%v) and could not be written to a file, retrying it: %v", ef.Tender, ef.N, deadLetterAfter, ef.Err, err)
		return false
	}
	i.markHandled(ef.Key) // not retried again by this process; the next start tries it once
	i.out("ibas: DEAD LETTER: %s milestone %d failed %d rounds, parked in %s, continuing with later events: %v", ef.Tender, ef.N, deadLetterAfter, i.dlDir, ef.Err)
	return true
}

// retryDeadLetters gives every parked event one more try at start-up; a success removes its file.
func (i *ibas) retryDeadLetters(ctx context.Context) {
	files, _ := filepath.Glob(filepath.Join(i.dlDir, "dl-*.json"))
	for _, f := range files {
		data, err := sealed.ReadPrivateFile(f)
		var dl deadLetter
		if err != nil || json.Unmarshal(data, &dl) != nil {
			i.out("ibas: cannot read dead-letter file %s", f)
			continue
		}
		payload, _ := json.Marshal(map[string]any{"tenderID": dl.TenderID, "n": dl.N})
		if err := i.handle(ctx, event{Name: eventPaymentRequested, Payload: payload, Block: dl.Block}); err != nil {
			i.out("ibas: dead-letter %s milestone %d still fails: %v", dl.TenderID, dl.N, err)
			continue
		}
		if ctx.Err() == nil {
			_ = os.Remove(f)
			i.out("ibas: dead-letter %s milestone %d resolved", dl.TenderID, dl.N)
		}
	}
}

// handle pays the milestone of one PaymentRequested event. Transient failures (reading the milestone,
// the submit) are retried with bounded exponential backoff, re-reading the milestone before every
// submit; if they persist the error is returned so that the caller restarts the stream at this block.
func (i *ibas) handle(ctx context.Context, ev event) error {
	if ev.Name != eventPaymentRequested {
		return nil
	}
	var p struct {
		TenderID string `json:"tenderID"`
		N        int    `json:"n"`
	}
	if err := json.Unmarshal(ev.Payload, &p); err != nil || !validID(p.TenderID) || p.N <= 0 {
		i.out("ibas: ignoring a malformed %s event in block %d", eventPaymentRequested, ev.Block)
		return nil
	}
	key := fmt.Sprintf("%s/%d", p.TenderID, p.N)
	i.mu.Lock()
	done := i.handed[key]
	i.mu.Unlock()
	if done {
		return nil
	}
	n := strconv.Itoa(p.N)
	var lastErr error
	var ref string // set once the advice is signed; reused by every retry so the reference stays the same
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			i.sleep(ctx, backoffBase<<(attempt-1))
		}
		if ctx.Err() != nil {
			return nil
		}
		res, err := i.l.Evaluate("GetMilestone", p.TenderID, n)
		if err != nil {
			lastErr = fmt.Errorf("cannot read milestone %s of %s: %w", n, p.TenderID, err)
			continue
		}
		var ms struct {
			Status       string `json:"status"`
			EvidenceHash string `json:"evidenceHash"`
		}
		if err := json.Unmarshal(res, &ms); err != nil {
			i.out("ibas: cannot parse milestone %s of %s: %v", n, p.TenderID, err)
			return nil
		}
		if ms.Status != statusApproved {
			i.out("ibas: skip %s milestone %s (status %s, not %s)", p.TenderID, n, ms.Status, statusApproved)
			if ms.Status == statusPaid {
				i.markHandled(key)
			}
			return nil
		}
		if ref == "" {
			amount, err := i.scheduledAmount(p.TenderID, p.N)
			if err != nil {
				lastErr = err
				continue
			}
			if amount <= 0 {
				i.out("ibas: REFUSED to pay %s milestone %s: the on-chain schedule has no positive amount for it", p.TenderID, n)
				return nil
			}
			i.sleep(ctx, i.delay)
			if ctx.Err() != nil {
				return nil
			}
			if ref, err = i.signAdvice(p.TenderID, p.N, ms.EvidenceHash, amount); err != nil {
				i.out("ibas: cannot sign the payment advice for %s milestone %s: %v", p.TenderID, n, err)
				return nil
			}
		}
		if _, err := i.l.SubmitContext(ctx, "RecordPayment", p.TenderID, n, ref); err != nil {
			if notApproved(err) {
				i.out("ibas: skip %s milestone %s (no longer %s)", p.TenderID, n, statusApproved)
				i.markHandled(key)
				return nil
			}
			lastErr = fmt.Errorf("payment of %s milestone %s failed: %w", p.TenderID, n, err)
			continue
		}
		i.markHandled(key)
		i.paid.Add(1)
		i.out("ibas: paid %s milestone %s ref %s", p.TenderID, n, ref)
		return nil
	}
	return &eventFailure{Key: key, Tender: p.TenderID, N: p.N, Err: lastErr}
}

// scheduledAmount reads the milestone's amount from the tender's payment schedule on the ledger; 0
// means n is outside the schedule. The advice carries exactly this amount.
func (i *ibas) scheduledAmount(tender string, n int) (int64, error) {
	res, err := i.l.Evaluate("GetTender", tender)
	if err != nil {
		return 0, fmt.Errorf("cannot read tender %s: %w", tender, err)
	}
	var t struct {
		Milestones []int64 `json:"milestones"`
	}
	if err := json.Unmarshal(res, &t); err != nil {
		return 0, fmt.Errorf("unexpected GetTender response: %w", err)
	}
	if n < 1 || n > len(t.Milestones) {
		return 0, nil
	}
	return t.Milestones[n-1], nil
}

func (i *ibas) markHandled(key string) {
	i.mu.Lock()
	i.handed[key] = true
	i.mu.Unlock()
}

// signAdvice signs the payment advice (tender, milestone, evidence hash) as an ES256 JWS, stores it
// and returns the on-chain reference "IBAS-<tender>-<n>.<sha256 of the JWS>".
func (i *ibas) signAdvice(tender string, n int, evidenceHash string, amount int64) (string, error) {
	jti, err := jws.NewJti()
	if err != nil {
		return "", err
	}
	serial := fmt.Sprintf("IBAS-%s-%d", tender, n)
	iat := i.now().Unix()
	token, err := jws.Sign(i.key, jws.IBASKid, jws.Attestation{
		Claims:   jws.Claims{Iss: jws.IBASIssuer, Sub: serial, Iat: iat, Exp: iat + jws.Lifetime, Jti: jti},
		TenderID: tender, N: n, EvidenceHash: evidenceHash, Amount: amount,
	})
	if err != nil {
		return "", err
	}
	ref := jws.ChainRef(serial, token)
	// The file is named by the hash (a tender ID may hold characters that are not safe in a file name).
	// It is kept even if the submit later fails: an orphan advice is harmless, a lost one is not.
	name := "ibas-" + ref[strings.LastIndex(ref, ".")+1:] + ".jws"
	if err := sealed.WritePrivateFile(i.attDir, name, []byte(token), false); err != nil {
		return "", err
	}
	return ref, nil
}

func (i *ibas) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "paid": i.paid.Load()})
	})
	return mux
}

func splitList(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func runIbas(ctx context.Context, args []string, d deps) error {
	fs, c := newFlags("ibas", d, "127.0.0.1:8092", "finance/ibas1")
	delay := fs.Duration("delay", 0, "")
	start := fs.Uint64("start-block", 0, "")
	if err := parse(fs, args); err != nil {
		return err
	}
	startGiven := false
	fs.Visit(func(f *flag.Flag) { startGiven = startGiven || f.Name == "start-block" })
	if *delay < 0 {
		return usageError("--delay must not be negative")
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
	key, err := loadOrCreateKey(c.stateDir, "ibas")
	if err != nil {
		return err
	}
	l, src, err := d.connect(c.network, c.as)
	if err != nil {
		return err
	}
	defer l.Close()
	var logMu sync.Mutex
	startBlock := *start
	if !startGiven {
		startBlock = loadCursor(c.stateDir) // default: resume after the last processed block
	}
	o := newIbas(l, src, key, filepath.Join(c.stateDir, "attestations"), filepath.Join(c.stateDir, "dead-letter"), *delay, startBlock, func(format string, a ...any) {
		logMu.Lock()
		defer logMu.Unlock()
		fmt.Fprintf(d.stdout, format+"\n", a...)
	})
	o.now = d.now
	o.cursorDir = c.stateDir
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); o.run(rctx) }()
	err = serveTLS(rctx, d, ln, o.handler(), c.stateDir, "ibas", auth)
	cancel()
	<-done
	return err
}
