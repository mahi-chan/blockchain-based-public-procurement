# Performance summary (single host)

Mean of 3 runs of 60 s each. Latencies are of successful transactions in ms (submit = until commit is
confirmed by the gateway); TPS counts successes only; failures are the mean per 60 s run.

| workers | mode | TPS | p50 | p95 | p99 | failures |
|---|---|---|---|---|---|---|
| 1 | submit (SubmitBid) | 12.4 | 61 | 167 | 192 | 0 |
| 5 | submit, one shared tender | 7.1 | 115 | 273 | 348 | 1698 |
| 20 | submit, one shared tender | 4.0 | 235 | 485 | 714 | 5570 |
| 5 | submit, one tender per worker | 32.6 | 118 | 301 | 407 | 0 |
| 20 | submit, one tender per worker | 54.9 | 293 | 763 | 942 | 0 |
| 20 | query (GetTender, civil/public) | 2779 | 7 | 10 | 12 | 0 |

Shared-tender failures are all `PHANTOM_READ_CONFLICT`: `SubmitBid` range-scans the tender's bids for the
duplicate-commitment check, so two bidders whose bids land in the same block conflict and the later one is
invalidated at commit (the client must resubmit). This is chaincode behaviour under contention on one tender, not
a network fault. With one tender per worker (`--spread`) there are no conflicts, which is the platform's raw write
throughput. Failed attempts return quickly, so the TPS of the shared rows is mostly the conflict rate.
Single-bidder latency (~60 ms p50) is far below `BatchTimeout` (1 s): the SmartBFT orderer cut a batch as soon as the
pending transaction arrived, so the timeout did not dominate here.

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

Raw data: `runs.log` (one line per run). Per-transaction CSVs (`--out`) were not committed (14 MB; reproduce with the README).
