// Command pcbd-bench measures SubmitBid and GetTender throughput and latency against a running network.
//
//	pcbd-bench --setup --tender T --workers 20      register PE + bench bidders, publish T, register its opening key
//	pcbd-bench --tender T --workers 5 --mode submit --duration 60s --out run.csv
//
// Each submit worker is one bench bidder (bppa/bench<i>) replacing its own bid in a loop, so workers never
// conflict on a key; with --spread each also has its own tender (SubmitBid range-scans the tender's bids, so
// bidders on one tender can hit PHANTOM_READ_CONFLICT). Query workers read GetTender as civil/public (public data, no bid reads before OPENED).
package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"

	"pcbd/internal/fabric"
)

// ledger is the part of a gateway session the bench uses (faked in tests).
type ledger interface {
	Submit(fn string, args ...string) ([]byte, error)
	Evaluate(fn string, args ...string) ([]byte, error)
	Close()
	CertFingerprint() string // hex SHA-256 of the DER certificate, as RegisterBidder expects
}

type session struct{ *fabric.Session }

func (s session) CertFingerprint() string {
	fp := sha256.Sum256(s.Identity().Cert.Raw)
	return hex.EncodeToString(fp[:])
}

type connector func(user string) (ledger, error)

func gateway(network string) connector {
	return func(user string) (ledger, error) {
		s, err := fabric.Connect(network, user)
		if err != nil {
			return nil, err
		}
		return session{s}, nil
	}
}

func sha(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func benchUser(i int) string { return "bppa/bench" + strconv.Itoa(i) }

// setup is idempotent for the PE and bidders (already-registered errors are ignored); the tender must be new.
func setup(connect connector, tenders []string, n int, closing time.Duration) error {
	reg, err := connect("bppa/registrar1")
	if err != nil {
		return err
	}
	defer reg.Close()
	_, _ = reg.Submit("RegisterProcuringEntity", "LGEDMSP") // already registered on a re-run
	for i := 0; i < n; i++ {
		s, err := connect(benchUser(i))
		if err != nil {
			return err
		}
		fp := s.CertFingerprint()
		s.Close()
		if _, err := reg.Submit("RegisterBidder", fmt.Sprintf("B1%02d", i), sha("REG-"+strconv.Itoa(i)), fp); err != nil {
			fmt.Fprintf(os.Stderr, "RegisterBidder B1%02d: %v (continuing)\n", i, err)
		}
	}
	pe, err := connect("lged/pe1")
	if err != nil {
		return err
	}
	defer pe.Close()
	for _, tender := range tenders {
		if err := publish(pe, reg, tender, closing); err != nil {
			return err
		}
	}
	return nil
}

func publish(pe, reg ledger, tender string, closing time.Duration) error {
	c := time.Now().Add(closing).Unix()
	if _, err := pe.Submit("PublishTender", tender, "bench "+tender, "RFQ", sha("doc-"+tender), sha("est-"+tender), "0", "1",
		strconv.FormatInt(c, 10), strconv.FormatInt(c+10, 10)); err != nil {
		return fmt.Errorf("PublishTender: %w", err)
	}
	// BPPA's peer may not have committed the new tender yet (the gateway endorses on the caller's peer)
	for attempt := 1; ; attempt++ {
		_, err := reg.Submit("RegisterOpeningKey", tender, sha("key-"+tender))
		if err == nil {
			return nil
		}
		if attempt == 10 {
			return fmt.Errorf("RegisterOpeningKey: %w", err)
		}
		time.Sleep(retryWait)
	}
}

var retryWait = time.Second

type sample struct {
	start time.Time
	lat   time.Duration
	err   error
}

func runBench(connect connector, tenders []string, mode string, workers int, dur time.Duration) ([]sample, time.Duration, error) {
	sessions := make([]ledger, workers)
	for w := range sessions {
		user := "civil/public"
		if mode == "submit" {
			user = benchUser(w)
		}
		s, err := connect(user)
		if err != nil {
			return nil, 0, err
		}
		defer s.Close()
		sessions[w] = s
	}
	var (
		mu  sync.Mutex
		out []sample
		wg  sync.WaitGroup
	)
	begin := time.Now()
	deadline := begin.Add(dur)
	for w := range sessions {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for time.Now().Before(deadline) {
				t0 := time.Now()
				var err error
				if mode == "submit" {
					var b [32]byte
					_, _ = rand.Read(b[:]) // unique commitment: duplicates across bidders are rejected
					_, err = sessions[w].Submit("SubmitBid", tenders[w%len(tenders)], hex.EncodeToString(b[:]), "ipfs://bench/"+tenders[w%len(tenders)])
				} else {
					_, err = sessions[w].Evaluate("GetTender", tenders[w%len(tenders)])
				}
				mu.Lock()
				out = append(out, sample{t0, time.Since(t0), err})
				mu.Unlock()
			}
		}(w)
	}
	wg.Wait()
	return out, time.Since(begin), nil
}

func writeCSV(path string, samples []sample) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600) // #nosec G304 -- operator-chosen --out results file, written 0600
	if err != nil {
		return err
	}
	w := csv.NewWriter(f)
	_ = w.Write([]string{"start_unix_ms", "latency_ms", "status"})
	for _, s := range samples {
		st := "ok"
		if s.err != nil {
			st = "fail: " + s.err.Error()
		}
		_ = w.Write([]string{strconv.FormatInt(s.start.UnixMilli(), 10), strconv.FormatInt(s.lat.Milliseconds(), 10), st})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func main() {
	network := flag.String("network", "../network", "network directory")
	tender := flag.String("tender", "", "tender id")
	workers := flag.Int("workers", 1, "concurrent workers (bench bidders)")
	mode := flag.String("mode", "submit", "submit or query")
	dur := flag.Duration("duration", 60*time.Second, "run length")
	out := flag.String("out", "", "CSV file for the per-transaction samples")
	spread := flag.Bool("spread", false, "one tender per worker (T-0, T-1, ...): SubmitBid scans all bids of its tender, so bidders sharing a tender conflict")
	doSetup := flag.Bool("setup", false, "register the PE and --workers bench bidders, publish --tender, register its opening key")
	closing := flag.Duration("closing", 2*time.Hour, "setup: tender closes this long from now")
	flag.Parse()
	if *tender == "" || *workers < 1 || (*mode != "submit" && *mode != "query") {
		fmt.Fprintln(os.Stderr, "usage: pcbd-bench --tender T [--setup] [--workers N] [--mode submit|query] [--duration 60s] [--out f.csv]")
		os.Exit(2)
	}
	tenders := []string{*tender}
	if *spread {
		tenders = nil
		for i := 0; i < *workers; i++ {
			tenders = append(tenders, *tender+"-"+strconv.Itoa(i))
		}
	}
	if *doSetup {
		if err := setup(gateway(*network), tenders, *workers, *closing); err != nil {
			fmt.Fprintln(os.Stderr, "setup:", err)
			os.Exit(1)
		}
		fmt.Println("setup done")
		return
	}
	samples, elapsed, err := runBench(gateway(*network), tenders, *mode, *workers, *dur)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	sum, firstErr := summarizeSamples(samples, elapsed)
	if *out != "" {
		if err := writeCSV(*out, samples); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	fmt.Printf("RESULT mode=%s workers=%d spread=%t tps=%.2f p50=%dms p95=%dms p99=%dms max=%dms failures=%d\n",
		*mode, *workers, *spread, sum.TPS, sum.P50.Milliseconds(), sum.P95.Milliseconds(), sum.P99.Milliseconds(), sum.Max.Milliseconds(), sum.Failures)
	if firstErr != nil {
		fmt.Fprintln(os.Stderr, "first failure:", firstErr)
	}
	if !healthy(len(samples), sum.Failures) {
		fmt.Fprintln(os.Stderr, "run unhealthy: no successful transaction or more than half failed")
		os.Exit(1)
	}
}

// summarizeSamples splits samples into successes and failures and returns the first failure.
func summarizeSamples(samples []sample, elapsed time.Duration) (Summary, error) {
	var lat []time.Duration
	fails := 0
	var firstErr error
	for _, s := range samples {
		if s.err != nil {
			fails++
			if firstErr == nil {
				firstErr = s.err
			}
		} else {
			lat = append(lat, s.lat)
		}
	}
	return Summarize(lat, fails, elapsed), firstErr
}

// healthy is false when nothing succeeded or over half failed (e.g. an auth error must not look like "TPS 0, exit 0").
func healthy(total, failures int) bool { return total > 0 && failures*2 <= total }
