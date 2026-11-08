package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

var listenRe = regexp.MustCompile(`listening on https://(\S+) `)

func waitListening(t *testing.T, out *lockedBuf) string {
	t.Helper()
	for i := 0; i < 500; i++ {
		if m := listenRe.FindStringSubmatch(out.String()); m != nil {
			return m[1]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("server did not start: %q", out.String())
	return ""
}

func tlsClient(t *testing.T, certPath string) *http.Client {
	t.Helper()
	pemData, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemData) {
		t.Fatal("bad cert")
	}
	return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}}
}

type fakeSource struct {
	mu      sync.Mutex
	streams [][]event // one entry per subscription
	starts  []uint64
	errOnce error
}

func (s *fakeSource) Events(ctx context.Context, start uint64) (<-chan event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starts = append(s.starts, start)
	if s.errOnce != nil {
		e := s.errOnce
		s.errOnce = nil
		return nil, e
	}
	ch := make(chan event, 16)
	if len(s.streams) > 0 {
		for _, e := range s.streams[0] {
			ch <- e
		}
		s.streams = s.streams[1:]
		close(ch) // stream ends: run must resubscribe
		return ch, nil
	}
	go func() { <-ctx.Done(); close(ch) }() // idle stream
	return ch, nil
}

func reqEvent(tender string, n int, block uint64) event {
	return event{Name: "PaymentRequested", Block: block, Payload: []byte(fmt.Sprintf(`{"tenderID":%q,"n":%d,"status":"APPROVED","approvals":2}`, tender, n))}
}

type fakeMilestones struct {
	*fakeLedger
	status map[string]string // "tender/n" -> status
}

func (m *fakeMilestones) Evaluate(fn string, args ...string) ([]byte, error) {
	m.mu.Lock()
	m.calls = append(m.calls, call{nil, "?" + fn, args})
	st, ok := m.status[args[0]+"/"+args[1]]
	m.mu.Unlock()
	if !ok {
		return nil, errors.New("milestone not found")
	}
	return []byte(fmt.Sprintf(`{"status":%q,"evidenceHash":"abc"}`, st)), nil
}

func (m *fakeMilestones) Submit(fn string, args ...string) ([]byte, error) {
	res, err := m.fakeLedger.Submit(fn, args...)
	if err == nil && fn == "RecordPayment" {
		m.mu.Lock()
		m.status[args[0]+"/"+args[1]] = "PAID"
		m.mu.Unlock()
	}
	return res, err
}

func payments(f *fakeLedger) []call {
	var out []call
	for _, c := range f.snapshot() {
		if c.fn == "RecordPayment" {
			out = append(out, c)
		}
	}
	return out
}

func testIbas(l ledger, src eventSource, log *lockedBuf) *ibas {
	o := newIbas(l, src, 0, 0, func(f string, a ...any) { fmt.Fprintf(log, f+"\n", a...) })
	o.sleep = func(context.Context, time.Duration) {}
	return o
}

func runUntil(t *testing.T, o *ibas, cond func() bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { o.run(ctx); close(done) }()
	for i := 0; i < 500 && !cond(); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
}

func TestIbasPaysApprovedMilestoneOnce(t *testing.T) {
	m := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"DEMO-A/1": "APPROVED"}}
	src := &fakeSource{streams: [][]event{{
		{Name: "TenderPublished", Block: 3, Payload: []byte(`{}`)},
		reqEvent("DEMO-A", 1, 7),
		reqEvent("DEMO-A", 1, 8), // duplicate delivery
	}}}
	var log lockedBuf
	runUntil(t, testIbas(m, src, &log), func() bool { return strings.Contains(log.String(), "paid") })
	p := payments(m.fakeLedger)
	if len(p) != 1 || p[0].args[0] != "DEMO-A" || p[0].args[1] != "1" || !strings.HasPrefix(p[0].args[2], "IBAS-DEMO-A-1.") {
		t.Fatalf("payments %+v", p)
	}
	if !strings.Contains(log.String(), "ibas: paid DEMO-A milestone 1 ref IBAS-DEMO-A-1.") {
		t.Fatalf("log %q", log.String())
	}
	if strings.Count(log.String(), "paid") != 1 {
		t.Fatalf("log %q", log.String())
	}
	if src.starts[0] != 0 {
		t.Fatalf("start %v", src.starts)
	}
}

func TestIbasReplayAfterRestartDoesNotPayAgain(t *testing.T) {
	m := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"DEMO-A/1": "APPROVED"}}
	src := func() *fakeSource { return &fakeSource{streams: [][]event{{reqEvent("DEMO-A", 1, 7)}}} }
	var log1, log2 lockedBuf
	runUntil(t, testIbas(m, src(), &log1), func() bool { return strings.Contains(log1.String(), "paid") })
	// a new process replays the same event from block 0: the ledger says PAID, so it only skips
	runUntil(t, testIbas(m, src(), &log2), func() bool { return strings.Contains(log2.String(), "skip") })
	if n := len(payments(m.fakeLedger)); n != 1 {
		t.Fatalf("%d payments after restart, want 1", n)
	}
	if !strings.Contains(log2.String(), "status PAID") {
		t.Fatalf("log %q", log2.String())
	}
}

func TestIbasSkipsOtherStatusesAndHandlesErrors(t *testing.T) {
	m := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"A/1": "PENDING", "A/2": "APPROVED", "A/3": "APPROVED"}}
	m.errs["RecordPayment"] = errors.New("boom")
	src := &fakeSource{streams: [][]event{{
		reqEvent("A", 1, 1), // not APPROVED
		reqEvent("A", 9, 2), // unknown milestone
		{Name: "PaymentRequested", Block: 3, Payload: []byte(`junk`)},
		{Name: "PaymentRequested", Block: 3, Payload: []byte(`{"tenderID":"../x","n":1}`)},
		{Name: "PaymentRequested", Block: 3, Payload: []byte(`{"tenderID":"A","n":0}`)},
		reqEvent("A", 2, 4), // submit fails
	}}}
	var log lockedBuf
	runUntil(t, testIbas(m, src, &log), func() bool { return strings.Contains(log.String(), "failed") })
	out := log.String()
	for _, want := range []string{"skip A milestone 1 (status PENDING", "cannot read milestone 9", "malformed", "payment of A milestone 2 failed: boom"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	// a race lost to another payer is a skip, not an error
	m.errs["RecordPayment"] = errors.New("milestone is PAID, APPROVED required")
	src2 := &fakeSource{streams: [][]event{{reqEvent("A", 3, 5)}}}
	var log2 lockedBuf
	runUntil(t, testIbas(m, src2, &log2), func() bool { return strings.Contains(log2.String(), "no longer") })
	if !strings.Contains(log2.String(), "no longer APPROVED") {
		t.Fatalf("log %q", log2.String())
	}
}

func TestIbasResubscribesFromLastBlock(t *testing.T) {
	m := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"A/1": "APPROVED"}}
	src := &fakeSource{errOnce: errors.New("peer down"), streams: [][]event{{reqEvent("A", 1, 12)}}}
	var log lockedBuf
	runUntil(t, testIbas(m, src, &log), func() bool {
		src.mu.Lock()
		defer src.mu.Unlock()
		return len(src.starts) >= 3
	})
	src.mu.Lock()
	defer src.mu.Unlock()
	if len(src.starts) < 3 || src.starts[0] != 0 || src.starts[1] != 0 || src.starts[2] != 12 {
		t.Fatalf("subscription starts %v", src.starts)
	}
	if !strings.Contains(log.String(), "cannot subscribe") || !strings.Contains(log.String(), "resubscribing from block 12") {
		t.Fatalf("log %q", log.String())
	}
}

func TestIbasDelayAndCancelDuringDelay(t *testing.T) {
	m := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"A/1": "APPROVED"}}
	src := &fakeSource{streams: [][]event{{reqEvent("A", 1, 1)}}}
	var log lockedBuf
	o := testIbas(m, src, &log)
	o.delay = 3 * time.Second
	var got time.Duration
	o.sleep = func(_ context.Context, d time.Duration) {
		if d == 3*time.Second {
			got = d
		}
	}
	runUntil(t, o, func() bool { return strings.Contains(log.String(), "paid") })
	if got != 3*time.Second {
		t.Fatalf("delay %v", got)
	}
	// real sleepCtx honours cancellation and zero
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	sleepCtx(ctx, time.Hour)
	sleepCtx(ctx, 0)
	if time.Since(start) > time.Second {
		t.Fatal("sleepCtx ignored cancellation")
	}
	sleepCtx(context.Background(), time.Millisecond)
	// cancelled while waiting out the delay: no payment
	m2 := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"A/1": "APPROVED"}}
	ctx2, cancel2 := context.WithCancel(context.Background())
	o2 := testIbas(m2, &fakeSource{}, &log)
	o2.sleep = func(context.Context, time.Duration) { cancel2() }
	o2.handle(ctx2, reqEvent("A", 1, 1))
	if len(payments(m2.fakeLedger)) != 0 {
		t.Fatal("paid after shutdown")
	}
}

func TestPaymentRefHashesAdvice(t *testing.T) {
	a, b := paymentRef("T", 1, "e1"), paymentRef("T", 1, "e2")
	if a == b || !regexp.MustCompile(`^IBAS-T-1\.[0-9a-f]{64}$`).MatchString(a) || a != paymentRef("T", 1, "e1") {
		t.Fatalf("%s %s", a, b)
	}
}

func TestRunIbasServesHealthzAndStops(t *testing.T) {
	m := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"DEMO-A/1": "APPROVED"}}
	src := &fakeSource{streams: [][]event{{reqEvent("DEMO-A", 1, 2)}}}
	var out lockedBuf
	state := filepath.Join(t.TempDir(), "s")
	d := deps{getenv: func(k string) string {
		if k == "PCBD_NETWORK" {
			return "/net"
		}
		return ""
	}, stdout: &out, stderr: io.Discard, now: time.Now,
		connect: func(n, u string) (ledger, eventSource, error) {
			if n != "/net" || u != "finance/ibas1" {
				t.Errorf("connect(%q,%q)", n, u)
			}
			return m, src, nil
		}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int)
	go func() { done <- run(ctx, []string{"ibas", "--listen", "127.0.0.1:0", "--state-dir", state}, d) }()
	addr := waitListening(t, &out)
	client := tlsClient(t, filepath.Join(state, "ibas-tls.crt"))
	var body string
	for i := 0; i < 300; i++ {
		resp, err := client.Get("https://" + addr + "/healthz")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		body = string(b)
		if strings.Contains(body, `"paid":1`) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(body, `"paid":1`) {
		t.Fatalf("healthz %s", body)
	}
	cancel()
	if rc := <-done; rc != 0 {
		t.Fatalf("exit %d", rc)
	}
	if !m.closed {
		t.Fatal("session not closed")
	}
}
