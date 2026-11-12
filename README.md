# ProcureChain-BD

ProcureChain-BD is a prototype of a permissioned blockchain for public procurement in Bangladesh, built as an MSc
assignment (Topic 15, "blockchain for public procurement transparency"). It records each tender's life cycle on a
Hyperledger Fabric network: publication, sealed bids, a Merkle seal of the bid set, threshold opening, reveal,
evaluation, standstill, complaints, award and, optionally, contract and payment milestones. Red-flag conditions
(single bid, late amendment, abnormally low or clustered prices, late payment) are written to an audit queue.

The design and the reasoning are in `report/ProcureChain-BD_Report.docx`. This README describes what is built and
how to run it.

## What runs

- Fabric 3.1.5 (Fabric CA 1.5.22) on a single host, in Docker. Everything is TLS, including the CAs.
- 8 organisations, 8 Fabric CAs, 7 SmartBFT orderers (f = 2), 6 peers, one channel `procurement`.
- Chaincode (Go, `chaincode/`) running as a service (CCaaS) with mutual TLS, one container per peer organisation.
- Key-level endorsement policies that real peers enforce (tender, award, complaint and bidder records).
- Sealed bids: encrypted packages in IPFS (Kubo), the opening key split 3-of-5 over PE, BPPA, CAG, ACC and BCC
  (no organisation holds two shares). Opening needs approvals from three organisations, at most one from the PE.
- Bid identities and prices stay confidential until the tender is OPENED (enforced in the chaincode).
- Oracle simulators for the bank and the IBAS payment system, signing ES256 attestations.
- A public portal (`app/cmd/pcbd-api`), bound to loopback by default.
- Keys are generated per organisation with openssl (`network/scripts/org-bootstrap.sh`); no cryptogen.

## Prerequisites

- Linux with Docker and Docker Compose v2. Your user must be able to run `docker` without sudo.
- Go 1.27 or newer (both modules declare `go 1.27.3`).
- Fabric 3.1.5 binaries (`peer`, `orderer`, `osnadmin`, `configtxgen`, `discover`) and Fabric CA 1.5.22
  `fabric-ca-client`, on `PATH` or in `~/fabric/fabric-samples/bin` (override with `FABRIC_SAMPLES`).
  `.ci/integration-setup.sh` installs the pinned versions and images. It needs `curl` and `sha256sum`.
- `jq` and `openssl`.

The performance figures below come from a laptop with 8 cores and 15 GiB RAM.

## Run the demo

```sh
./scripts/demo.sh
```

The script brings up the network (`network/network.sh up`, `channel`, `enroll`, `deploy demo`), then drives two
tenders through the life cycle with the `pcbd` CLI:

- DEMO-A: five sealed bids, opening by the committee from three partial decryptions, one bidder who reveals a wrong
  price, evaluation, award, contract and payment.
- DEMO-B: a single bid, which raises the SINGLE_BID flag.

The deployed chaincode is the `demotime` build, in which one "day" is 5 seconds. Every outcome is asserted; the script
prints `DEMO COMPLETE` only if all of them match the plan.

The script wipes an existing network (ledgers, CA state and bid secrets). It refuses to do that unless
`PCBD_ALLOW_WIPE=1` is set (`CI=true` implies it).

To run the network by hand, see `network/README.md` (`up`, `channel`, `enroll`, `deploy [demo]`, `smoke`, `down`).

## Public portal

With the network up (after the demo):

```sh
cd app && go run ./cmd/pcbd-api --network ../network --as civil/public
```

Open http://127.0.0.1:8090. The portal listens on loopback. It needs `--public` to listen on another address.

## Client portal (showcase)

`app/cmd/pcbd-api` serves a government-style, server-rendered portal: each of 16 demo accounts signs in and walks a
whole tender through real Fabric transactions (publish, sealed bid, bank guarantee, threshold opening, reveal,
evaluation, award, complaint, performance security, milestones, payment). The public JSON dashboard stays at `/`.

```
scripts/showcase.sh start    # network + portal + tunnel; prints where the account sheet is (needs cloudflared installed by you)
scripts/showcase.sh link     # the current https://*.trycloudflare.com URL (changes on every tunnel start)
scripts/showcase.sh status | stop | reset-passwords
scripts/showcase.sh reset    # wipes the showcase ledger and accounts; asks you to type RESET (or --yes)
```

State and the account sheet live in `~/.procurechain-showcase` (never in the repo). Nothing is downloaded by the
scripts. Docs: [docs/DEMO_GUIDE.md](docs/DEMO_GUIDE.md) (walk-through for the teacher),
[docs/DEPLOYMENT.md](docs/DEPLOYMENT.md) (CI/CD, self-hosted runner, rollback).

## Tests

Fast unit tests (the same commands CI runs on every push):

```sh
cd chaincode && go test -buildvcs=false ./... -cover   # never with -tags demotime
cd app && go test -race ./...
```

Integration tests (need Docker and the Fabric binaries; the test brings the network up and down itself):

```sh
.ci/integration-setup.sh
cd app/e2e && go test -race -tags integration -timeout 30m .
```

`PCBD_E2E_REUSE=1` keeps a network that is already up, for development. The integration tests cover every chaincode
flag, roles, deadlines, key-level and default endorsement policies, the 3-of-5 threshold opening through IPFS, five
bidders submitting to one tender at the same time, and a fault test in which 2 of the 7 orderers are stopped and the
network still commits. The fault test is in `app/e2e/fault_test.go`.

Performance measurements and how to reproduce them: `perf/README.md`, results in `perf/results/summary.md`.

## Continuous integration

`.github/workflows/ci.yml` runs on every push:

1. Lint: gofmt, go vet, shellcheck, actionlint, hadolint.
2. Unit tests with the race detector and a coverage floor of 84%, fuzzing, and gosec, govulncheck, gitleaks and trivy.
3. Integration tests on the live network: `scripts/demo.sh`, the e2e scenario tests and the load check.
4. Build.

## Layout

| Path | Contents |
|---|---|
| `chaincode/` | Fabric chaincode (rules R0–R19, queries, key-level policies). See `chaincode/README.md`. |
| `app/cmd/pcbd` | Command-line client for the tender life cycle (used by `demo.sh`) |
| `app/cmd/pcbd-api` | Public portal and REST API |
| `app/cmd/pcbd-oracle` | Bank and IBAS oracle simulators |
| `app/cmd/pcbd-bench` | Load generator for `perf/` |
| `app/internal/` | Fabric client, sealed bids, threshold opening, IPFS, JWS attestations |
| `app/e2e/` | Integration tests (build tag `integration`) |
| `network/` | Fabric network: compose files, scripts, `network/README.md` |
| `scripts/demo.sh` | End-to-end demo; `scripts/data/` holds its inputs |
| `perf/` | Performance method and results |
| `report/` | Assignment report (`.docx`) and build scripts |
| `docs/IMPLEMENTATION_PLAN.md` | Build plan and design decisions |

## Scale-downs

The report describes the full design. The running system is a single-host version of it:

| Report design | Running system | Why |
|---|---|---|
| 2 endorsing peers per organisation, regional and DR peers | 1 peer per peer organisation, all on one Docker host | Hardware. Policies are unchanged; only redundancy is reduced. |
| Many procuring entities | One PE organisation (LGED) in the demo | One PE exercises every PE rule. |
| Org root CA offline in an HSM, plus an intermediate CA | Each organisation's root CA key signs its Fabric CA directly; software keys | No HSM. |
| IPFS cluster of three or more nodes | One Kubo node | Hardware. |
| Pedersen DKG for the opening key | Trusted-dealer Shamir split; the private key is never reassembled after the split | Time. The dealer must be a neutral organisation and must shred its copies. |
| Real bank, IBAS and registry systems | Go simulators that sign JWS attestations | No access to the real systems. |
| Day counts of the Public Procurement Rules | Demo build: 1 day = 5 s (`-tags demotime`). Production build: 86400 s | A full life cycle would take months. Ratios are unchanged. |

## Known limits

- **Bid packages are not proven to match the commitment.** Nothing shows that an uploaded package encrypts the
  committed price. A bidder can upload a bad package and decide after the opening whether to reveal (a last look).
  The mitigation is forfeiture of the bid security for an unrevealed bid. Verifiable encryption is future work.
- **Trusted dealer.** Whoever runs `pcbd opening keygen` briefly holds the whole opening key. The DKG (plan Task 11.5)
  would remove that step.
- **Not built:** HSM or smart-card keys; an offline root with an intermediate CA; a three-node IPFS swarm (Task 11.4);
  two peers per organisation and a DR site; the endorsement-time ±30 s clock check (Task 11.3, the chaincode only uses
  its deadline grace periods); daily public anchoring (Task 11.6); pseudonymous bid keys and a KYC private data
  collection.
- **Confidentiality boundary.** Members of other organisations that can read the channel can still read block contents.
  Hiding bid identities from them relies on the chaincode checks, not on private data.
- **Single host.** Orderers, peers, CouchDB, IPFS and the load generator share one machine. Measured numbers are
  indicative only and show that the expected load is far below that machine's capacity; they are not a capacity plan.
- **Oracles are simulators** with their own signing keys. They show the protocol, not the real institutions' keys.

## Performance (single host, indicative)

Mean of three 60-second runs on the 8-core laptop described above (Fabric 3.1.5, 7 orderers, 6 peers). The
spread between runs is large on a shared host, so read these as orders of magnitude.

| Workload | Throughput | p50 latency |
|---|---|---|
| `SubmitBid`, 1 worker, shared tender | 8.3 tx/s | 132 ms |
| `SubmitBid`, 5 workers, shared tender | 27.1 tx/s | 126 ms |
| `SubmitBid`, 20 workers, shared tender | 53.4 tx/s | 337 ms |
| Query (`GetTender`), 20 workers | 2241 queries/s | 8 ms |

Full table, failures and the method: `perf/results/summary.md`.

## Security notes

- Secrets are generated by `network/network.sh up` into `network/.env.local` and are not committed. The generated
  directories (`network/organizations/`, `network/exchange/`, `network/channel-artifacts/`) are git-ignored too.
- Host ports are bound to 127.0.0.1.
- Repository secrets for CI come from GitHub, not from the code.
- The oracle simulators use mutual TLS; see `app/README.md` for how their trust keys must be handed over.
