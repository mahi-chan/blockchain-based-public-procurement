package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	eventPaymentRequested = "PaymentRequested"
	statusApproved        = "APPROVED"
	statusPaid            = "PAID"
	retryDelay            = 2 * time.Second
)

type ibas struct {
	l      ledger
	src    eventSource
	delay  time.Duration
	start  uint64
	out    func(format string, args ...any) // one log line, newline added
	sleep  func(ctx context.Context, d time.Duration)
	paid   atomic.Int64
	mu     sync.Mutex
	handed map[string]bool // milestones already paid or seen as paid by this process
}

func newIbas(l ledger, src eventSource, delay time.Duration, start uint64, out func(string, ...any)) *ibas {
	return &ibas{l: l, src: src, delay: delay, start: start, out: out, sleep: sleepCtx, handed: map[string]bool{}}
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

// run follows the PaymentRequested events from block start until ctx ends. A dropped stream
// is resubscribed from the last block seen; replayed events are harmless because handle checks
// the milestone status on the ledger before it submits.
func (i *ibas) run(ctx context.Context) {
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
			i.handle(ctx, ev)
		}
	}
}

func (i *ibas) handle(ctx context.Context, ev event) {
	if ev.Name != eventPaymentRequested {
		return
	}
	var p struct {
		TenderID string `json:"tenderID"`
		N        int    `json:"n"`
	}
	if err := json.Unmarshal(ev.Payload, &p); err != nil || !idRe.MatchString(p.TenderID) || p.N <= 0 {
		i.out("ibas: ignoring a malformed %s event in block %d", eventPaymentRequested, ev.Block)
		return
	}
	key := fmt.Sprintf("%s/%d", p.TenderID, p.N)
	i.mu.Lock()
	done := i.handed[key]
	i.mu.Unlock()
	if done {
		return
	}
	n := strconv.Itoa(p.N)
	res, err := i.l.Evaluate("GetMilestone", p.TenderID, n)
	if err != nil {
		i.out("ibas: cannot read milestone %s of %s: %v", n, p.TenderID, err)
		return
	}
	var ms struct {
		Status       string `json:"status"`
		EvidenceHash string `json:"evidenceHash"`
	}
	if err := json.Unmarshal(res, &ms); err != nil {
		i.out("ibas: cannot parse milestone %s of %s: %v", n, p.TenderID, err)
		return
	}
	if ms.Status != statusApproved {
		i.out("ibas: skip %s milestone %s (status %s, not %s)", p.TenderID, n, ms.Status, statusApproved)
		if ms.Status == statusPaid {
			i.markHandled(key)
		}
		return
	}
	i.sleep(ctx, i.delay)
	if ctx.Err() != nil {
		return
	}
	ref := paymentRef(p.TenderID, p.N, ms.EvidenceHash)
	if _, err := i.l.Submit("RecordPayment", p.TenderID, n, ref); err != nil {
		if strings.Contains(err.Error(), statusApproved+" required") {
			i.out("ibas: skip %s milestone %s (no longer %s)", p.TenderID, n, statusApproved)
			i.markHandled(key)
			return
		}
		i.out("ibas: payment of %s milestone %s failed: %v", p.TenderID, n, err)
		return
	}
	i.markHandled(key)
	i.paid.Add(1)
	i.out("ibas: paid %s milestone %s ref %s", p.TenderID, n, ref)
}

func (i *ibas) markHandled(key string) {
	i.mu.Lock()
	i.handed[key] = true
	i.mu.Unlock()
}

// paymentRef is "IBAS-<tender>-<n>.<sha256 of the payment advice>". The advice (tender, milestone,
// evidence hash) stays off chain; only its hash is recorded.
func paymentRef(tender string, n int, evidenceHash string) string {
	advice, _ := json.Marshal(map[string]any{"tenderID": tender, "n": n, "evidenceHash": evidenceHash})
	sum := sha256.Sum256(advice)
	return fmt.Sprintf("IBAS-%s-%d.%s", tender, n, hex.EncodeToString(sum[:]))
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
	if *delay < 0 {
		return usageError("--delay must not be negative")
	}
	ln, err := listenLoopback(c.listen)
	if err != nil {
		return err
	}
	defer ln.Close()
	l, src, err := d.connect(c.network, c.as)
	if err != nil {
		return err
	}
	defer l.Close()
	var logMu sync.Mutex
	o := newIbas(l, src, *delay, *start, func(format string, a ...any) {
		logMu.Lock()
		defer logMu.Unlock()
		fmt.Fprintf(d.stdout, format+"\n", a...)
	})
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); o.run(rctx) }()
	err = serveTLS(rctx, d, ln, o.handler(), c.stateDir, "ibas")
	cancel()
	<-done
	return err
}
