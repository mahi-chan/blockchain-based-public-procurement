# Performance measurements

`pcbd-bench` (app/cmd/pcbd-bench) drives `SubmitBid` (one bench bidder `bppa/bench<i>` per worker, each looping
fresh commitments) or `GetTender` (as `civil/public`) against a running network and prints one `RESULT` line
(TPS, p50/p95/p99/max, failures). `--out` writes every transaction (start, latency, status) to CSV.

## Reproduce

Needs Docker, the Fabric 3.1.5 binaries on `PATH` (see network/README.md) and Go. Do not run it next to the e2e tests.

```bash
export PATH=$HOME/fabric/fabric-samples/bin:$HOME/.local/go/bin:$PATH
network/network.sh down && network/network.sh up && network/network.sh channel
network/network.sh enroll --bench 20          # bppa/bench0..19 (bidder ids B100..B119)
network/network.sh deploy demo
cd app && go build -o bin/pcbd-bench ./cmd/pcbd-bench
T=BENCH-$(date +%s)
bin/pcbd-bench --network ../network --tender $T --setup --workers 20     # PE allow-list, bidders, tender (closes in 2 h), opening key
bin/pcbd-bench --network ../network --tender $T --workers 5  --mode submit --duration 60s --out ../perf/results/submit-w5.csv
bin/pcbd-bench --network ../network --tender $T --workers 20 --mode query  --duration 60s
# one tender per worker (no contention between bidders): setup and run both with --spread
bin/pcbd-bench --network ../network --tender S1 --spread --setup --workers 20
bin/pcbd-bench --network ../network --tender S1 --spread --workers 20 --mode submit --duration 60s
network/network.sh down
```

`RegisterBidder` errors "already registered" in `--setup` are ignored (re-runs). Bids must be placed before the
tender's `closingAt` (2 h by default, `--closing` to change); the run is bounded by `--duration`.

## Why two submit variants

`SubmitBid` scans every bid of the tender (duplicate-commitment check). Bidders sharing one tender therefore
conflict (`PHANTOM_READ_CONFLICT`) whenever two of their bids land in the same block. That is correct chaincode
behaviour, not a bench bug, but it makes "shared tender" failures a function of concurrency. `--spread` removes
it and shows the platform's raw write throughput. `results/runs.log` holds the raw lines and
`summary.md` the means.
