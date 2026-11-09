package main

import (
	"sort"
	"time"
)

// Summary is the result of one benchmark run (successful transactions only, except Failures).
type Summary struct {
	TPS                float64
	P50, P95, P99, Max time.Duration
	Failures           int
}

// Summarize computes throughput and nearest-rank percentiles of the successful latencies.
func Summarize(lat []time.Duration, failures int, elapsed time.Duration) Summary {
	s := Summary{Failures: failures}
	if elapsed > 0 {
		s.TPS = float64(len(lat)) / elapsed.Seconds()
	}
	if len(lat) == 0 {
		return s
	}
	sorted := append([]time.Duration(nil), lat...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	rank := func(pct int) time.Duration { return sorted[(len(sorted)*pct+99)/100-1] } // integer ceil(n*pct/100)
	s.P50, s.P95, s.P99, s.Max = rank(50), rank(95), rank(99), sorted[len(sorted)-1]
	return s
}
