//go:build integration

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"pcbd/internal/fabric"
)

// Load check sizes and the pass bounds. The bounds are generous on purpose: they catch a regression
// (failures, a stuck orderer, an order of magnitude of throughput), not noise on a 2 vCPU runner.
const (
	loadTx      = 200
	loadQueries = 500
	loadWorkers = 8

	maxCommitP95  = 15 * time.Second
	minThroughput = 2.0e6 // committed transactions per second
	maxQueryP95   = 5 * time.Second
	loadTxTimeout = 60 * time.Second
)

type phaseResult struct {
	lat     []time.Duration
	failed  int
	firstEr error
	wall    time.Duration
}

func (r phaseResult) pct(p float64) time.Duration {
	if len(r.lat) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), r.lat...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	i := int(float64(len(s))*p+0.9999999) - 1 // nearest rank
	if i < 0 {
		i = 0
	}
	if i >= len(s) {
		i = len(s) - 1
	}
	return s[i]
}

// runPhase runs n jobs on `workers` goroutines, timing each; job returns an error on failure.
func runPhase(n, workers int, job func(worker, i int) error) phaseResult {
	var (
		mu  sync.Mutex
		res phaseResult
		wg  sync.WaitGroup
	)
	next := make(chan int)
	start := time.Now()
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := range next {
				t0 := time.Now()
				err := job(w, i)
				d := time.Since(t0)
				mu.Lock()
				if err != nil {
					res.failed++
					if res.firstEr == nil {
						res.firstEr = err
					}
				} else {
					res.lat = append(res.lat, d)
				}
				mu.Unlock()
			}
		}(w)
	}
	for i := 0; i < n; i++ {
		next <- i
	}
	close(next)
	wg.Wait()
	res.wall = time.Since(start)
	return res
}

func ms(d time.Duration) string { return fmt.Sprintf("%dms", d.Milliseconds()) }

// loadCheck submits loadTx cheap transactions (PublishTender of a fresh tender, which goes through endorsement,
// BFT ordering and validation) with loadWorkers concurrent clients, then runs loadQueries reads, and asserts
// generous bounds. The result is printed as one line and written to .ci/artifacts/perf/results/ci-load.txt.
func loadCheck(t *testing.T, root string) {
	sessions := make([]*fabric.Session, loadWorkers)
	for w := range sessions {
		sessions[w] = connect(t, root, "lged/pe1", 30*time.Second, 30*time.Second, loadTxTimeout)
	}
	runID := time.Now().Unix()
	ids := make([]string, loadTx)
	for i := range ids {
		ids[i] = fmt.Sprintf("LOAD-%d-%04d", runID, i)
	}

	tx := runPhase(loadTx, loadWorkers, func(w, i int) error { return publish(sessions[w], ids[i]) })
	q := runPhase(loadQueries, loadWorkers, func(w, i int) error {
		id := ids[i%len(ids)]
		if !exists(sessions[w], id) {
			return fmt.Errorf("query for %s returned nothing", id)
		}
		return nil
	})

	tput := float64(len(tx.lat)) / tx.wall.Seconds()
	qput := float64(len(q.lat)) / q.wall.Seconds()
	summary := fmt.Sprintf("LOAD tx=%d workers=%d ok=%d failed=%d wall=%.1fs throughput=%.2f tx/s commit p50=%s p95=%s max=%s | queries=%d ok=%d failed=%d %.0f q/s p50=%s p95=%s",
		loadTx, loadWorkers, len(tx.lat), tx.failed, tx.wall.Seconds(), tput, ms(tx.pct(0.50)), ms(tx.pct(0.95)), ms(tx.pct(1)),
		loadQueries, len(q.lat), q.failed, qput, ms(q.pct(0.50)), ms(q.pct(0.95)))
	t.Log(summary)
	fmt.Println(summary)

	report := fmt.Sprintf("%s\n\nrun: %s\nbounds: failures=0, commit p95 < %s, throughput >= %.1f tx/s, query p95 < %s\nfirst tx error: %v\nfirst query error: %v\n",
		summary, time.Now().UTC().Format(time.RFC3339), maxCommitP95, minThroughput, maxQueryP95, tx.firstEr, q.firstEr)
	dir := filepath.Join(root, ".ci", "artifacts", "perf", "results")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Errorf("cannot create %s: %v", dir, err)
	} else if err := os.WriteFile(filepath.Join(dir, "ci-load.txt"), []byte(report), 0o600); err != nil {
		t.Errorf("cannot write ci-load.txt: %v", err)
	}

	// go test hides the output of passing tests, so also put the line on the Actions job summary page
	if path := os.Getenv("GITHUB_STEP_SUMMARY"); path != "" {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600); err == nil { // #nosec G304 -- path set by the Actions runner
			_, _ = fmt.Fprintf(f, "### e2e load check\n\n`%s`\n", summary)
			_ = f.Close()
		}
	}

	if tx.failed > 0 || q.failed > 0 {
		t.Errorf("load check: %d tx and %d queries failed; first: %v / %v", tx.failed, q.failed, tx.firstEr, q.firstEr)
	}
	if p := tx.pct(0.95); p >= maxCommitP95 {
		t.Errorf("load check: commit p95 %s >= bound %s", p, maxCommitP95)
	}
	if tput < minThroughput {
		t.Errorf("load check: throughput %.2f tx/s < bound %.1f tx/s", tput, minThroughput)
	}
	if p := q.pct(0.95); p >= maxQueryP95 {
		t.Errorf("load check: query p95 %s >= bound %s", p, maxQueryP95)
	}
}
