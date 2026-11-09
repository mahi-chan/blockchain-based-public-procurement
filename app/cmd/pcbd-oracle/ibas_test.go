package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"pcbd/internal/jws"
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

// tlsClient trusts the server certificate at certPath and presents client (nil for none).
func tlsClient(t *testing.T, certPath string, client *tls.Certificate) *http.Client {
	t.Helper()
	pemData, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemData) {
		t.Fatal("bad cert")
	}
	cfg := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	if client != nil {
		cfg.Certificates = []tls.Certificate{*client}
	}
	return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: cfg, DisableKeepAlives: true}}
}

type fakeSource struct {
	mu      sync.Mutex
	streams [][]event // one entry per subscription
	starts  []uint64
	errOnce error
	all     []event // when set, replayed from the requested block on every subscription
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
	if s.all != nil { // replay mode: every subscription gets the events from start on and stays open
		for _, e := range s.all {
			if e.Block >= start {
				ch <- e
			}
		}
		go func() { <-ctx.Done(); close(ch) }()
		return ch, nil
	}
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
	status   map[string]string // "tender/n" -> status
	schedule string            // GetTender JSON; default: three milestones
}

func (m *fakeMilestones) Evaluate(fn string, args ...string) ([]byte, error) {
	m.mu.Lock()
	m.calls = append(m.calls, call{nil, "?" + fn, args})
	if fn == "GetTender" {
		m.mu.Unlock()
		if m.schedule != "" {
			return []byte(m.schedule), nil
		}
		return []byte(`{"milestones":[1000,2000,3000]}`), nil
	}
	st, ok := m.status[args[0]+"/"+args[1]]
	m.mu.Unlock()
	if !ok {
		return nil, errors.New("milestone not found")
	}
	return []byte(fmt.Sprintf(`{"status":%q,"evidenceHash":"abc"}`, st)), nil
}

func (m *fakeMilestones) SubmitContext(ctx context.Context, fn string, args ...string) ([]byte, error) {
	res, err := m.fakeLedger.SubmitContext(ctx, fn, args...)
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

func testIbas(t *testing.T, l ledger, src eventSource, log *lockedBuf) *ibas {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	key, err := loadOrCreateKey(dir, "ibas")
	if err != nil {
		t.Fatal(err)
	}
	o := newIbas(l, src, key, filepath.Join(dir, "attestations"), filepath.Join(dir, "dead-letter"), 0, 0, func(f string, a ...any) { fmt.Fprintf(log, f+"\n", a...) })
	o.now = func() time.Time { return t0 }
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
	runUntil(t, testIbas(t, m, src, &log), func() bool { return strings.Contains(log.String(), "paid") })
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
	runUntil(t, testIbas(t, m, src(), &log1), func() bool { return strings.Contains(log1.String(), "paid") })
	// a new process replays the same event from block 0: the ledger says PAID, so it only skips
	runUntil(t, testIbas(t, m, src(), &log2), func() bool { return strings.Contains(log2.String(), "skip") })
	if n := len(payments(m.fakeLedger)); n != 1 {
		t.Fatalf("%d payments after restart, want 1", n)
	}
	if !strings.Contains(log2.String(), "status PAID") {
		t.Fatalf("log %q", log2.String())
	}
}

func TestIbasSkipsOtherStatusesAndMalformedEvents(t *testing.T) {
	m := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"A/1": "PENDING", "A/3": "APPROVED"}}
	src := &fakeSource{streams: [][]event{{
		reqEvent("A", 1, 1), // not APPROVED
		{Name: "PaymentRequested", Block: 3, Payload: []byte(`junk`)},
		{Name: "PaymentRequested", Block: 3, Payload: []byte(`{"tenderID":"a|b","n":1}`)},
		{Name: "PaymentRequested", Block: 3, Payload: []byte(`{"tenderID":"A","n":0}`)},
		reqEvent("A", 3, 4),
	}}}
	var log lockedBuf
	m.errs["RecordPayment"] = errors.New("milestone is PAID, APPROVED required") // lost a race to another payer
	runUntil(t, testIbas(t, m, src, &log), func() bool { return strings.Contains(log.String(), "no longer") })
	out := log.String()
	for _, want := range []string{"skip A milestone 1 (status PENDING", "malformed", "skip A milestone 3 (no longer APPROVED)"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "malformed") != 3 {
		t.Errorf("malformed events: %s", out)
	}
}

func TestIbasRetriesTransientSubmitFailureAndPaysOnce(t *testing.T) {
	m := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"A/1": "APPROVED"}}
	m.failOnce["RecordPayment"] = errors.New("MVCC_READ_CONFLICT")
	src := &fakeSource{streams: [][]event{{reqEvent("A", 1, 5)}}}
	var log lockedBuf
	o := testIbas(t, m, src, &log)
	var slept []time.Duration
	o.sleep = func(_ context.Context, d time.Duration) {
		if d > 0 {
			slept = append(slept, d)
		}
	}
	runUntil(t, o, func() bool { return strings.Contains(log.String(), "paid") })
	var refs []string
	for _, c := range m.submits() {
		if c.fn == "RecordPayment" {
			refs = append(refs, c.args[2])
		}
	}
	if len(refs) != 2 || refs[0] != refs[1] { // one failed attempt, one success, the same reference
		t.Fatalf("submits %v", refs)
	}
	if strings.Count(log.String(), "ibas: paid") != 1 || len(slept) == 0 || slept[0] != backoffBase {
		t.Fatalf("log %q slept %v", log.String(), slept)
	}
	// the milestone was re-read before the second submit
	reads := 0
	for _, c := range m.snapshot() {
		if c.fn == "?GetMilestone" {
			reads++
		}
	}
	if reads < 2 {
		t.Fatalf("%d milestone reads", reads)
	}
}

func TestIbasRetriesTransientReadFailure(t *testing.T) {
	m := &flakyReads{fakeMilestones: &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"A/1": "APPROVED"}}, failures: 2}
	src := &fakeSource{streams: [][]event{{reqEvent("A", 1, 5)}}}
	var log lockedBuf
	runUntil(t, testIbas(t, m, src, &log), func() bool { return strings.Contains(log.String(), "paid") })
	if strings.Count(log.String(), "ibas: paid") != 1 || len(payments(m.fakeLedger)) != 1 {
		t.Fatalf("log %q", log.String())
	}
}

type flakyReads struct {
	*fakeMilestones
	failures int
}

func (f *flakyReads) Evaluate(fn string, args ...string) ([]byte, error) {
	if f.failures > 0 {
		f.failures--
		return nil, errors.New("peer down")
	}
	return f.fakeMilestones.Evaluate(fn, args...)
}

func TestIbasPersistentFailureRestartsStreamAtThatBlock(t *testing.T) {
	m := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"A/1": "APPROVED"}}
	m.errs["RecordPayment"] = errors.New("orderer unreachable")
	src := &fakeSource{streams: [][]event{{reqEvent("A", 1, 9)}, {}}}
	var log lockedBuf
	o := testIbas(t, m, src, &log)
	runUntil(t, o, func() bool {
		src.mu.Lock()
		defer src.mu.Unlock()
		return len(src.starts) >= 2
	})
	src.mu.Lock()
	defer src.mu.Unlock()
	if src.starts[1] != 9 {
		t.Fatalf("resubscribed from %v, want 9", src.starts)
	}
	if n := len(payments(m.fakeLedger)); n != maxAttempts {
		t.Fatalf("%d attempts, want %d", n, maxAttempts)
	}
	if !strings.Contains(log.String(), "giving up on the event of block 9") || !strings.Contains(log.String(), "orderer unreachable") {
		t.Fatalf("log %q", log.String())
	}
}

func TestIbasSignsAdviceAndReferencesItsHash(t *testing.T) {
	m := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"T/2026-1/2": "APPROVED"}}
	src := &fakeSource{streams: [][]event{{reqEvent("T/2026-1", 2, 3)}}}
	var log lockedBuf
	o := testIbas(t, m, src, &log)
	runUntil(t, o, func() bool { return strings.Contains(log.String(), "paid") })
	p := payments(m.fakeLedger)
	if len(p) != 1 {
		t.Fatalf("payments %v", p)
	}
	ref := p[0].args[2]
	hash := ref[strings.LastIndex(ref, ".")+1:]
	data, err := os.ReadFile(filepath.Join(o.attDir, "ibas-"+hash+".jws"))
	if err != nil {
		t.Fatal(err)
	}
	if ref != jws.ChainRef("IBAS-T/2026-1-2", string(data)) {
		t.Fatalf("ref %s does not hash the stored JWS", ref)
	}
	v := &jws.Verifier{Pub: &o.key.PublicKey, Kid: jws.IBASKid, Now: func() time.Time { return t0 }}
	var att jws.Attestation
	if err := v.Verify(string(data), &att); err != nil {
		t.Fatal(err)
	}
	if att.Iss != "FinanceMSP" || att.TenderID != "T/2026-1" || att.N != 2 || att.EvidenceHash != "abc" || att.Exp != att.Iat+600 {
		t.Fatalf("claims %+v", att)
	}
	st, _ := os.Stat(filepath.Join(o.attDir, "ibas-"+hash+".jws"))
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
}

func TestIbasResubscribesFromLastBlock(t *testing.T) {
	m := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"A/1": "APPROVED"}}
	src := &fakeSource{errOnce: errors.New("peer down"), streams: [][]event{{reqEvent("A", 1, 12)}}}
	var log lockedBuf
	runUntil(t, testIbas(t, m, src, &log), func() bool {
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
	o := testIbas(t, m, src, &log)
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
	o2 := testIbas(t, m2, &fakeSource{}, &log)
	o2.sleep = func(context.Context, time.Duration) { cancel2() }
	o2.handle(ctx2, reqEvent("A", 1, 1))
	if len(payments(m2.fakeLedger)) != 0 {
		t.Fatal("paid after shutdown")
	}
}

func TestRunIbasServesHealthzOverMutualTLSAndStops(t *testing.T) {
	m := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"DEMO-A/1": "APPROVED"}}
	src := &fakeSource{streams: [][]event{{reqEvent("DEMO-A", 1, 2)}}}
	var out lockedBuf
	state := filepath.Join(t.TempDir(), "s")
	ca := newCA(t, "test client ca")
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
	go func() {
		done <- run(ctx, []string{"ibas", "--listen", "127.0.0.1:0", "--state-dir", state, "--client-ca", ca.file(t), "--allow-client", "pcbd-demo-client"}, d)
	}()
	addr := waitListening(t, &out)
	cc := ca.client(t, "pcbd-demo-client")
	client := tlsClient(t, filepath.Join(state, "ibas-tls.crt"), &cc)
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

// poisonLedger refuses payments for A/1 only.
type poisonLedger struct {
	*fakeMilestones
	poisoned bool
}

func (p *poisonLedger) SubmitContext(ctx context.Context, fn string, args ...string) ([]byte, error) {
	if p.poisoned && fn == "RecordPayment" && args[0] == "A" && args[1] == "1" {
		p.fakeLedger.rec(nil, fn, args)
		return nil, errors.New("chaincode: something permanent")
	}
	return p.fakeMilestones.SubmitContext(ctx, fn, args...)
}

func TestIbasDeadLettersPoisonEventAndContinues(t *testing.T) {
	base := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"A/1": "APPROVED", "A/2": "APPROVED"}}
	m := &poisonLedger{fakeMilestones: base, poisoned: true}
	src := &fakeSource{all: []event{reqEvent("A", 1, 9), reqEvent("A", 2, 10)}}
	var log lockedBuf
	o := testIbas(t, m, src, &log)
	runUntil(t, o, func() bool { base.mu.Lock(); defer base.mu.Unlock(); return base.status["A/2"] == "PAID" })
	base.mu.Lock()
	paid2 := base.status["A/2"]
	base.mu.Unlock()
	if paid2 != "PAID" {
		t.Fatalf("a later payment was blocked behind the poison event: %q", log.String())
	}
	if !strings.Contains(log.String(), "DEAD LETTER: A milestone 1") {
		t.Fatalf("log %q", log.String())
	}
	files, _ := filepath.Glob(filepath.Join(o.dlDir, "dl-*.json"))
	if len(files) != 1 {
		t.Fatalf("dead-letter files %v", files)
	}
	st, _ := os.Stat(files[0])
	ds, _ := os.Stat(o.dlDir)
	data, _ := os.ReadFile(files[0])
	if st.Mode().Perm() != 0o600 || ds.Mode().Perm() != 0o700 || !strings.Contains(string(data), "something permanent") || !strings.Contains(string(data), `"n":1`) {
		t.Fatalf("dead letter %v %v %s", st.Mode().Perm(), ds.Mode().Perm(), data)
	}
	n := 0
	for _, c := range m.submits() {
		if c.fn == "RecordPayment" && c.args[1] == "1" {
			n++
		}
	}
	if n != deadLetterAfter*maxAttempts {
		t.Fatalf("%d attempts on the poison event, want %d", n, deadLetterAfter*maxAttempts)
	}

	// restart with the fault fixed: the dead letter is retried once and removed
	m.poisoned = false
	var log2 lockedBuf
	o2 := testIbas(t, m, &fakeSource{}, &log2)
	o2.dlDir = o.dlDir
	runUntil(t, o2, func() bool { return strings.Contains(log2.String(), "resolved") })
	if base.status["A/1"] != "PAID" {
		t.Fatalf("dead letter not retried: %q", log2.String())
	}
	if left, _ := filepath.Glob(filepath.Join(o.dlDir, "dl-*.json")); len(left) != 0 {
		t.Fatalf("resolved dead letter not removed: %v", left)
	}
	// a dead letter that still fails stays, without blocking start-up
	m.poisoned = true
	base.status["A/1"] = "APPROVED"
	o.handed = map[string]bool{}
	o.deadLetter(&eventFailure{Key: "A/1", Tender: "A", N: 1, Err: errors.New("x")}, 9)
	var log3 lockedBuf
	o3 := testIbas(t, m, &fakeSource{}, &log3)
	o3.dlDir = o.dlDir
	runUntil(t, o3, func() bool { return strings.Contains(log3.String(), "still fails") })
	if left, _ := filepath.Glob(filepath.Join(o.dlDir, "dl-*.json")); len(left) != 1 {
		t.Fatalf("failing dead letter removed: %v", left)
	}
	// a corrupt file is reported, not fatal
	os.WriteFile(filepath.Join(o.dlDir, "dl-bad.json"), []byte("junk"), 0o600)
	var log4 lockedBuf
	o4 := testIbas(t, m, &fakeSource{}, &log4)
	o4.dlDir = o.dlDir
	runUntil(t, o4, func() bool { return strings.Contains(log4.String(), "cannot read dead-letter") })
}

func TestIbasSignsTheScheduledAmountAndRefusesOutsideTheSchedule(t *testing.T) {
	m := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"A/2": "APPROVED", "A/4": "APPROVED"}}
	src := &fakeSource{streams: [][]event{{reqEvent("A", 4, 1), reqEvent("A", 2, 2)}}} // 4 is not in the 3-entry schedule
	var log lockedBuf
	o := testIbas(t, m, src, &log)
	runUntil(t, o, func() bool { return len(payments(m.fakeLedger)) == 1 })
	if !strings.Contains(log.String(), "REFUSED to pay A milestone 4") {
		t.Errorf("no refusal logged:\n%s", log.String())
	}
	ps := payments(m.fakeLedger)
	if len(ps) != 1 || ps[0].args[1] != "2" {
		t.Fatalf("payments %v", ps)
	}
	entries, _ := filepath.Glob(filepath.Join(filepath.Dir(o.attDir), "attestations", "ibas-*.jws"))
	if len(entries) != 1 {
		t.Fatalf("%d advice files", len(entries))
	}
	raw, _ := os.ReadFile(entries[0])
	parts := strings.Split(string(raw), ".")
	claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
	if !strings.Contains(string(claims), `"amount":2000`) {
		t.Fatalf("advice claims %s lack the scheduled amount 2000", claims)
	}
}

func TestIbasRefusesZeroScheduledAmount(t *testing.T) {
	m := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"A/1": "APPROVED"}, schedule: `{"milestones":[0]}`}
	src := &fakeSource{streams: [][]event{{reqEvent("A", 1, 1)}}}
	var log lockedBuf
	runUntil(t, testIbas(t, m, src, &log), func() bool { return strings.Contains(log.String(), "REFUSED") })
	if len(payments(m.fakeLedger)) != 0 {
		t.Fatal("paid a zero-amount milestone")
	}
}

// An event that cannot be parked keeps retrying: the stream must never move past an unrecorded payment.
func TestIbasUnwritableDeadLetterKeepsRetrying(t *testing.T) {
	base := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"A/1": "APPROVED", "A/2": "APPROVED"}}
	m := &poisonLedger{fakeMilestones: base, poisoned: true}
	src := &fakeSource{all: []event{reqEvent("A", 1, 9), reqEvent("A", 2, 10)}}
	var log lockedBuf
	o := testIbas(t, m, src, &log)
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	o.dlDir = filepath.Join(blocker, "dl") // a directory below a regular file cannot be created
	runUntil(t, o, func() bool { return strings.Contains(log.String(), "could not be written to a file, retrying it") })
	if o.handed["A/1"] {
		t.Fatal("an unparked poison event was marked handled")
	}
	base.mu.Lock()
	defer base.mu.Unlock()
	if base.status["A/2"] == "PAID" {
		t.Fatal("the cursor moved past an unparked poison event")
	}
}
