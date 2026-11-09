# Performance summary (single host)

Mean of 3 runs of 60 s each (`runs.log` has the verbatim tool output of every run). Latencies are of successful
transactions in ms (submit = until the gateway confirms the commit); TPS counts successes only. p50/p95/p99 are the
mean of the per-run percentiles (approximate, not percentiles of the pooled samples). Run-to-run spread is large on
a shared host (e.g. 20 workers, shared tender: 38 to 70 TPS), so read these as orders of magnitude.

Chaincode at main after PR #20 (SubmitBid checks duplicate commitments by a point read of a BIDCOMMIT index).

| workers | mode | TPS | p50 | p95 | p99 | failures per run |
|---|---|---|---|---|---|---|
| 1 | submit, shared tender | 8.3 | 132 | 218 | 290 | 0 |
| 5 | submit, shared tender | 27.1 | 126 | 419 | 535 | 0 |
| 20 | submit, shared tender | 53.4 | 337 | 715 | 861 | 0 |
| 5 | submit, tender per worker (`--spread`) | 33.2 | 134 | 290 | 408 | 0 |
| 20 | submit, tender per worker (`--spread`) | 42.1 | 390 | 1040 | 1374 | 0 |
| 20 | query (GetTender, civil/public) | 2241 | 8 | 12 | 14 | 0 |

Shared and per-worker tenders now perform alike (differences are within run-to-run noise): bidders no longer
conflict on a shared tender.

## Before PR #20 (chaincode of main at e7a565c, measured with bench commit ff4d5f3): contention baseline

`SubmitBid` range-scanned the tender's bids, so bidders sharing a tender failed with `PHANTOM_READ_CONFLICT` when
their bids landed in the same block. Same machine and setup, mean of 3 runs (superseded by the table above):

| workers | mode | TPS | p50 | p95 | p99 | failures per run |
|---|---|---|---|---|---|---|
| 1 | submit, shared tender | 12.4 | 61 | 167 | 192 | 0 |
| 5 | submit, shared tender | 7.1 | 115 | 273 | 348 | 1698 |
| 20 | submit, shared tender | 4.0 | 235 | 485 | 714 | 5570 |

## Setup

- Machine: AMD Ryzen 7 4800H with Radeon Graphics, 16 threads (8 cores), 15 GiB RAM, Linux 7.0, Docker.
- Fabric 3.1.5 (CA 1.5.22), chaincode built with the demotime tag (`network.sh deploy demo`; logic identical, shorter
  deadlines), channel `procurement`, endorsement policy AND(BPPA, BCC).
- 7 SmartBFT orderers (one per org), 1 peer per org, CouchDB state DB, `BatchTimeout: 1s`, `MaxMessageCount: 50`
  (network/configtx.yaml).
- Client (pcbd-bench) on the same host, so these are single-host numbers: orderers, peers, CouchDB and the load
  generator share 8 cores. They are not production numbers; use them only to show that the expected load (a few
  bids per tender) is far below capacity.
- Tender closing = now + 2 h, so all runs were inside the bidding window; no run was shortened.
- BFT fault timings: see the CI fault test (app/e2e/fault_test.go, logged in the integration job); not re-run here.
- Per-transaction CSVs (`--out`) are not committed (14 MB); reproduce with the README.
