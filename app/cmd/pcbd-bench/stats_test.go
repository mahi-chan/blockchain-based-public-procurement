package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSummarizePercentiles(t *testing.T) {
	var lat []time.Duration
	for i := 100; i >= 1; i-- { // unsorted input
		lat = append(lat, time.Duration(i)*time.Millisecond)
	}
	s := Summarize(lat, 2, 10*time.Second)
	if s.P50 != 50*time.Millisecond || s.P95 != 95*time.Millisecond || s.P99 != 99*time.Millisecond || s.Max != 100*time.Millisecond {
		t.Fatalf("got %+v", s)
	}
	if s.Failures != 2 {
		t.Fatalf("failures = %d", s.Failures)
	}
}

func TestSummarizeTPS(t *testing.T) {
	s := Summarize(make([]time.Duration, 100), 0, 10*time.Second)
	if s.TPS != 10.0 {
		t.Fatalf("TPS = %v", s.TPS)
	}
}

func TestSummarizeEmpty(t *testing.T) {
	if s := Summarize(nil, 3, 0); s.TPS != 0 || s.P99 != 0 || s.Failures != 3 {
		t.Fatalf("got %+v", s)
	}
}

type fakeLedger struct {
	mu    *sync.Mutex
	calls *[]string
	fail  string // function name that errors
}

func (f fakeLedger) rec(fn string) ([]byte, error) {
	f.mu.Lock()
	*f.calls = append(*f.calls, fn)
	f.mu.Unlock()
	if fn == f.fail {
		return nil, errors.New("boom")
	}
	return nil, nil
}
func (f fakeLedger) Submit(fn string, _ ...string) ([]byte, error)   { return f.rec(fn) }
func (f fakeLedger) Evaluate(fn string, _ ...string) ([]byte, error) { return f.rec(fn) }
func (fakeLedger) Close()                                            {}
func (fakeLedger) CertFingerprint() string                           { return "ab" }

func fakeConnector(fail string) (connector, *[]string) {
	calls := &[]string{}
	mu := &sync.Mutex{}
	return func(string) (ledger, error) { return fakeLedger{mu, calls, fail}, nil }, calls
}

func count(calls []string, fn string) int {
	n := 0
	for _, c := range calls {
		if c == fn {
			n++
		}
	}
	return n
}

func TestSetup(t *testing.T) {
	c, calls := fakeConnector("")
	if err := setup(c, []string{"T"}, 3, time.Hour); err != nil {
		t.Fatal(err)
	}
	if count(*calls, "RegisterBidder") != 3 || count(*calls, "PublishTender") != 1 || count(*calls, "RegisterOpeningKey") != 1 {
		t.Fatalf("calls %v", *calls)
	}
	c, _ = fakeConnector("PublishTender")
	if err := setup(c, []string{"T"}, 1, time.Hour); err == nil {
		t.Fatal("publish failure must be reported")
	}
	retryWait = time.Millisecond
	c, _ = fakeConnector("RegisterOpeningKey")
	if err := setup(c, []string{"T"}, 1, time.Hour); err == nil {
		t.Fatal("key registration failure must be reported")
	}
	if err := setup(func(string) (ledger, error) { return nil, errors.New("no") }, []string{"T"}, 1, time.Hour); err == nil {
		t.Fatal("connect failure must be reported")
	}
}

func TestRunBenchAndCSV(t *testing.T) {
	for mode, fn := range map[string]string{"submit": "SubmitBid", "query": "GetTender"} {
		c, calls := fakeConnector("")
		s, el, err := runBench(c, []string{"T"}, mode, 2, 50*time.Millisecond)
		if err != nil || len(s) == 0 || el <= 0 || count(*calls, fn) != len(s) {
			t.Fatalf("%s: err %v samples %d calls %v", mode, err, len(s), len(*calls))
		}
	}
	c, _ := fakeConnector("SubmitBid")
	s, _, _ := runBench(c, []string{"T"}, "submit", 1, 20*time.Millisecond)
	if s[0].err == nil {
		t.Fatal("failure not recorded")
	}
	p := filepath.Join(t.TempDir(), "o.csv")
	if err := writeCSV(p, s); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "fail: boom") {
		t.Fatalf("csv: %s", b)
	}
	if err := writeCSV(filepath.Join(t.TempDir(), "no", "o.csv"), s); err == nil {
		t.Fatal("bad path must fail")
	}
	if _, _, err := runBench(func(string) (ledger, error) { return nil, errors.New("no") }, []string{"T"}, "query", 1, time.Millisecond); err == nil {
		t.Fatal("connect failure must be reported")
	}
}

func TestSummarizeSamplesAndHealthy(t *testing.T) {
	e := errors.New("denied")
	sum, first := summarizeSamples([]sample{{lat: time.Second}, {err: e}}, time.Second)
	if sum.Failures != 1 || sum.TPS != 1 || first != e {
		t.Fatalf("%+v %v", sum, first)
	}
	if !healthy(2, 1) || healthy(0, 0) || healthy(3, 2) || healthy(2, 2) {
		t.Fatal("healthy thresholds wrong")
	}
}
