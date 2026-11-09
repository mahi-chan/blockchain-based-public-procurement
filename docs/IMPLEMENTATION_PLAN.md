# ProcureChain-BD Runnable System Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking. In this repo the `coder` subagent executes one **phase** per dispatch (see "How to dispatch" at the end of each phase).

**Goal:** Turn the ProcureChain-BD design (report §3–§8) and the existing Go chaincode into a runnable Hyperledger Fabric v3 system on one laptop, with a one-command demo (`./scripts/demo.sh`) that brings up the network, deploys the chaincode, runs a full tender life cycle and prints the transparency flags.

**Architecture:** A single-host Docker deployment of a Fabric v3 consortium with the report's organisations: 7 SmartBFT orderers run by the 7 oversight bodies, 1 peer per peer organisation (BPPA, BCC, CAG, ACC, LGED as procuring entity, civil-society observer), client-only oracle organisations (Bangladesh Bank, Finance Division), and one Fabric CA per organisation that issues user certificates with `role`/`bidderId` attributes. The existing chaincode runs as chaincode-as-a-service (CCaaS). Off-chain parts (gateway client and CLI, sealed-bid tooling with threshold opening, IPFS, oracle simulators, REST API, dashboard) live in one new Go module `app/`, because Go is already installed and Node is not.

**Tech Stack:** Hyperledger Fabric 3.1.x (peer, orderer with BFT, osnadmin, cryptogen, configtxgen), Fabric CA 1.5.x, Docker Compose v5, Go 1.27.3, `github.com/hyperledger/fabric-gateway` (Go), `go.dedis.ch/kyber/v4` (Shamir shares + threshold ElGamal), Kubo (IPFS) Docker image, CouchDB 3.3, vanilla HTML/JS (no Node build). Optional: Hyperledger Caliper (needs Node 18+).

**Spec:** `report/sections/03-design.md`, `04-crypto.md`, `05-network.md`, `06-consensus.md`, `07-data.md`, `08-contract.md`; contract spec `chaincode/README.md`. Executors read the relevant section before each phase.

---

## Prerequisite check results (5 Nov 2026, this machine)

| Item | Found | Action |
|---|---|---|
| OS / arch | Ubuntu 24.04.5, x86_64, 16 cores, 15 GB RAM (about 3 GB free at check time), 47 GB disk free | Close heavy apps before Phase 1; the full network needs about 3–4 GB |
| Docker Engine | 29.9.2 installed | **Daemon refuses this user**: `permission denied ... /var/run/docker.sock`. User `bot13` is not in group `docker`. Fix in Phase 0 (needs sudo, user does it) |
| Docker Compose | v5.6.1 plugin | OK |
| Node / npm / npx | **missing** | Not needed for the MVP or the default path. Only needed for optional Caliper (Phase 9) |
| Go | 1.27.3 at `~/.local/go/bin` | OK (used for chaincode and `app/`) |
| jq, curl, openssl, git | present | OK |
| Fabric binaries / images | **missing** (`~/fabric` does not exist) | Install in Phase 0 |
| Ports in use | 53, 631, 3000, 3389, 5432, 6333, 6379, 8000, 8095, 8765 | Port plan below avoids all of them |

---

## Global Constraints

- Fabric version: **3.x with BFT ordering** (SmartBFT is native from Fabric v3.0). Pin the exact versions used in `network/.env` (`FABRIC_VERSION`, `CA_VERSION`). Report §3.2–3.3 name "SmartBFT ordering service of Hyperledger Fabric v3".
- Channel `procurement`; chaincode name `procurechain`, contract `ProcureContract`, version `1.0`, sequence `1`.
- MSP IDs fixed by the chaincode (`model.go`): `BPPAMSP`, `BankOracleMSP`, `FinanceMSP`. The other MSP IDs are fixed by this plan: `BCCMSP`, `CAGMSP`, `ACCMSP`, `CivilMSP`, `LGEDMSP`.
- Chaincode-level endorsement policy: `AND('BPPAMSP.peer','BCCMSP.peer')` (report §5.4 default "BPPA AND BCC").
- TENDER key-level policy: PE org AND BPPA (already set by `PublishTender`).
- Attribute names: `role`, `bidderId` (`AttrRole`, `AttrBidderID`). Role values exactly as `model.go`: REGISTRAR, PE_OFFICIAL, BIDDER, ORACLE_BANK, TOC_MEMBER, TEC_CHAIR, HOPE, REVIEW_PANEL, ENGINEER, MONITOR, ORACLE_IBAS.
- Commitments (must match chaincode byte for byte): bid `SHA256("PCBD-BID-v1|" + tenderID + "|" + bidderID + "|" + price + "|" + salt)`, estimate `SHA256("PCBD-EST-v1|" + tenderID + "|" + estimate + "|" + salt)`; lowercase hex; salt = 64 hex chars (32 random bytes); price decimal.
- Opening: 3-of-5 threshold; holders = 1 TOC member of the PE + 1 each of BPPA, CAG, ACC, BCC, no org holding ≥ t-1 shares (decision D1, 2026-11-09; report §4.4). Shares may only be combined after the chain shows the tender `OPENED` (R7).
- Determinism rules in `chaincode/README.md` stay in force. No `time.Now()` in chaincode (the optional skew check in Phase 11 is the single documented exception).
- Chaincode unit tests must keep passing: `cd chaincode && go test -buildvcs=false ./... -cover` → `ok`, coverage ≥ 83%. Never run chaincode tests with `-tags demotime`.
- Bind all host ports to `127.0.0.1`. No secrets committed: everything under `network/organizations/`, `network/channel-artifacts/`, `app/bin/`, `chaincode/build/`, `.pcbd/` and `opening-shares/` is gitignored.
- Working style (CLAUDE.md): smallest change per phase, no drive-by refactors, `TASKS.md` updated at the end of every phase with the files changed.
- Git: commit only when the user/dispatcher asks; work on a branch (`impl/phase-N`), never push to main.

## Review Focus

1. **Lost or overwritten bid secret.** A bidder who re-runs `pcbd bid seal` for the same tender must not silently lose the salt of the bid already on chain; a reasonable user expects a refusal unless `--force`. Test `TestSealRefusesToOverwriteSecret` in Task 5.2.
2. **Threshold opening with too few or duplicated shares.** Two shares, or three partials where two come from the same holder, must fail with a clear error, never return garbage plaintext. Tests `TestCombineNeedsThreshold` and `TestCombineRejectsDuplicateIndex` in Task 5.1.
3. **Deadline edges on a real network.** A bid whose proposal timestamp is before `closingAt` but which commits after it is accepted (chaincode uses the signed timestamp); a bid proposed after `closingAt` is rejected with a message containing `closed`; `CloseTender` before `closingAt` is rejected. Test `TestDeadlineEdges` in Task 8.2.
4. **Public dashboard leaking who has bid before the seal.** Report §7.3 says bidder identities must stay hidden until R6. `GET /api/tenders/{id}/bids` on a `PUBLISHED` tender must return only `{"count": n}`. Test `TestBidsHiddenBeforeSeal` in Task 7.1.
5. **Re-running the demo on a dirty machine.** Running `./scripts/demo.sh` twice in a row (stale containers, volumes, old CCaaS package ID) must succeed the second time. Verification step in Task 4.3.

---

## What gets scaled down from the report, and why

| Report design | Laptop build | Reason |
|---|---|---|
| 7 SmartBFT orderers (n=7, f=2, quorum 5) | **Kept: 7 BFT orderers** | Orderers are light (~60 MB each); keeping n=7 lets Phase 8 demonstrate f=2 exactly as §6.3 claims |
| 2 endorsing peers per org, committing peers at PE regional offices, DR site | 1 peer per peer org, no regional/DR peers, all on one Docker network | RAM (15 GB total). Topology and policies unchanged; only redundancy is reduced |
| Many PE organisations (LGED, RHD, PWD, ...) | One PE org: LGED (`LGEDMSP`) | One PE is enough to exercise every PE-scoped rule; more PEs are a copy of the same block |
| CouchDB beside every peer | CouchDB for the BPPA peer, LevelDB for the others | RAM. The chaincode uses only composite-key range queries, which LevelDB supports |
| Org root CA offline in HSM + intermediate Fabric CA | cryptogen generates each org's CA keypair; a Fabric CA server per org is started with that keypair (no HSM, no intermediate, CA TLS off on localhost) | No HSM on a laptop; certificates still chain to the MSP root in the channel config, so attribute certs are real |
| Smart-card / secure-enclave user keys | Software keys in MSP folders | No hardware tokens |
| IPFS cluster ≥3 nodes, replication 3, swarm key | One Kubo node (MVP); optional 3-node private swarm (Task 11.4) | RAM and time |
| Distributed key generation (Pedersen DKG) for the opening key | Trusted-dealer Shamir split of the ElGamal key (the report's stated fallback), but decryption is still threshold: the private key is never reassembled. DKG optional (Task 11.5) | Time; report §4.4 names Shamir as the fallback |
| Bank, IBAS, registry oracle nodes run by institutions | Go simulators with JWS-signed attestations, submitting with oracle identities | No access to real systems |
| Endorser ±30 s timestamp skew check | Not in MVP; optional (Task 11.3) | Needs a documented exception to the determinism rule |
| Day counts (28 d tender period etc.) | Chaincode built with `-tags demotime`: **1 day = 5 seconds** for the demo; a production build keeps 86400 | Otherwise a life cycle takes months. Rules and ratios are unchanged |
| Daily OpenTimestamps anchoring, OCDS feed, pseudonymous bid keys, KYC private data collection, separate AWARD key | Optional (Phase 11) or deferred, listed as remaining limitations | Not needed for a runnable demo; some need larger chaincode changes |

---

## Names, ports and identities (single reference for all phases)

Domain suffix `pcbd.bd`. Container name = host name. Host ports bound to 127.0.0.1.

**Peer organisations** (cryptogen `PeerOrgs`, `EnableNodeOUs: true`, SANS `localhost`, `127.0.0.1`):

| Org key | MSP ID | Domain | Peer (host port) | CA (host port) | State DB |
|---|---|---|---|---|---|
| bppa | BPPAMSP | bppa.pcbd.bd | peer0.bppa.pcbd.bd:7051 | ca.bppa.pcbd.bd:7054 | CouchDB `couchdb.bppa` |
| bcc | BCCMSP | bcc.pcbd.bd | peer0.bcc.pcbd.bd:8051 | 8054 | LevelDB |
| cag | CAGMSP | cag.pcbd.bd | peer0.cag.pcbd.bd:9051 | 9054 | LevelDB |
| acc | ACCMSP | acc.pcbd.bd | peer0.acc.pcbd.bd:10051 | 10054 | LevelDB |
| civil | CivilMSP | civil.pcbd.bd | peer0.civil.pcbd.bd:11051 (observer, never in a policy) | 11054 | LevelDB |
| bb | BankOracleMSP | bb.pcbd.bd | none (client-only, template count 0) | 12054 | – |
| finance | FinanceMSP | finance.pcbd.bd | none (client-only) | 13054 | – |
| lged | LGEDMSP | lged.pcbd.bd | peer0.lged.pcbd.bd:14051 | 14054 | LevelDB |

**Orderer organisations** (cryptogen `OrdererOrgs`, separate MSPs because cryptogen issues orderer-OU certs only there; each is operated by the institution in its name):

| Consenter ID | MSP ID | Host | Listen / admin host port |
|---|---|---|---|
| 1 | BPPAOrdererMSP | orderer.ord-bppa.pcbd.bd | 7050 / 7053 |
| 2 | BCCOrdererMSP | orderer.ord-bcc.pcbd.bd | 8050 / 8053 |
| 3 | CAGOrdererMSP | orderer.ord-cag.pcbd.bd | 9050 / 9053 |
| 4 | ACCOrdererMSP | orderer.ord-acc.pcbd.bd | 10050 / 10053 |
| 5 | CivilOrdererMSP | orderer.ord-civil.pcbd.bd | 11050 / 11053 |
| 6 | BBOrdererMSP | orderer.ord-bb.pcbd.bd | 12050 / 12053 |
| 7 | FinanceOrdererMSP | orderer.ord-finance.pcbd.bd | 13050 / 13053 |

**Other services:** CCaaS `procurechain-ccaas:9999` (docker network only); Kubo API `127.0.0.1:5001`; REST API `127.0.0.1:8090`; bank oracle `127.0.0.1:8091`; IBAS oracle `127.0.0.1:8092`. Docker network name `pcbd`.

**Users** (`network/users.csv`, columns `org,user,role,bidderId`; enrolled to `network/organizations/peerOrganizations/<domain>/users/<user>@<domain>/msp`). A CLI identity is written `org/user`, e.g. `lged/pe1`.

```
bppa,registrar1,REGISTRAR,
bppa,panel1,REVIEW_PANEL,
bppa,toc-bppa,TOC_MEMBER,
bppa,bidder1,BIDDER,B001
bppa,bidder2,BIDDER,B002
bppa,bidder3,BIDDER,B003
bppa,bidder4,BIDDER,B004
bppa,bidder5,BIDDER,B005
lged,pe1,PE_OFFICIAL,
lged,tec1,TEC_CHAIR,
lged,hope1,HOPE,
lged,toc1,TOC_MEMBER,
lged,toc2,TOC_MEMBER,
lged,toc3,TOC_MEMBER,
lged,eng1,ENGINEER,
civil,monitor1,MONITOR,
civil,public,,
cag,toc-cag,TOC_MEMBER,
cag,auditor1,,
acc,auditor1,,
bb,bank1,ORACLE_BANK,
finance,ibas1,ORACLE_IBAS,
```

Bidders sit in `BPPAMSP` (report §7.2 example: `creator: BPPAMSP / cert(role=BIDDER, bidderId=...)`). The 5 opening-key holders are `lged/toc1`, `lged/toc2`, `lged/toc3`, `bppa/toc-bppa`, `cag/toc-cag`; all five can also cast the on-chain `ApproveOpening` (R7 has no MSP restriction), so a cross-organisation quorum is possible.

**Channel policies** (`network/configtx.yaml`, report §5.4):
- Application `Admins` (channel config changes): `AND('BPPAMSP.admin','CAGMSP.admin','ACCMSP.admin',OutOf(5,'BPPAMSP.admin','BCCMSP.admin','CAGMSP.admin','ACCMSP.admin','CivilMSP.admin','LGEDMSP.admin','BankOracleMSP.admin','FinanceMSP.admin'))`
- Application `LifecycleEndorsement` and `Endorsement`: `AND('BPPAMSP.peer','CAGMSP.peer','ACCMSP.peer',OutOf(4,'BPPAMSP.peer','BCCMSP.peer','CAGMSP.peer','ACCMSP.peer','CivilMSP.peer','LGEDMSP.peer'))` (majority of the 6 orgs that have peers; bb and finance cannot approve a definition because they run no peer).
- Orderer `Admins` (consenter-set changes): `OutOf(5, <the 7 orderer MSP admins>)`.
- Orderer `BlockValidation`: `ImplicitOrderer SMARTBFT` (copy from fabric-samples `test-network/bft-config/configtx.yaml`).
- Readers/Writers: per-org `OR('<MSP>.member')`, `ImplicitMeta ANY` at group level.

---

## Target layout

```
network/
  .env                     FABRIC_VERSION, CA_VERSION, COUCHDB_VERSION, KUBO_VERSION, image tags
  env.sh                   PATH/FABRIC_CFG_PATH exports; setPeerEnv <org> [user]
  network.sh               up | channel | enroll | deploy | smoke | down   (single entry point)
  crypto-config.yaml       cryptogen input (8 peer orgs, 7 orderer orgs)
  configtx.yaml            orgs, policies, BFT orderer section, profile ProcurementChannel
  users.csv                user/role/bidderId table above
  compose/compose-net.yaml 7 orderers, 6 peers, couchdb.bppa
  compose/compose-ca.yaml  8 Fabric CA servers
  compose/compose-cc.yaml  procurechain-ccaas
  compose/compose-ipfs.yaml kubo
  scripts/crypto.sh  channel.sh  enroll.sh  deploy-cc.sh  smoke.sh
  organizations/           (generated, gitignored)
  channel-artifacts/       (generated, gitignored)
chaincode/                 existing; + timescale.go, timescale_demo.go, Dockerfile, ccaas/connection.json, ccaas/metadata.json
app/                       new Go module "pcbd"
  go.mod
  internal/fabric/         orgs.go (org table), session.go (Connect/Submit/Evaluate/Events), errors.go
  internal/sealed/         commitment.go, secret.go (local secret store), pkg.go (encrypted bid package)
  internal/opening/        threshold.go (keygen/split, partial, combine)
  internal/ipfs/           kubo.go (Add, Cat over HTTP RPC)
  internal/jws/            jws.go (ES256 compact sign/verify, stdlib only)
  cmd/pcbd/                CLI
  cmd/pcbd-oracle/         bank and ibas simulators
  cmd/pcbd-api/            REST API + embedded ui/ (index.html, app.js, style.css)
  cmd/pcbd-bench/          load generator
  e2e/                     //go:build e2e scenario tests against the live network
scripts/demo.sh            one-command demo
perf/results/              benchmark outputs (markdown + csv)
docs/IMPLEMENTATION_PLAN.md (this file)
README.md                  (new, Phase 10) quick start
```

Rationale: one Go module for every off-chain component keeps one dependency set and one test command (`cd app && go test ./...`). The UI sits under `cmd/pcbd-api/ui/` because `go:embed` cannot reach parent directories; this avoids a Node toolchain entirely. E2E tests live in `app/e2e/` (not `tests/e2e/`) so they can import `app/internal/...` without a third module.

---

## Changes to the existing chaincode (minimal, all in Phase 3 unless marked optional)

| Change | Why it is needed | Size |
|---|---|---|
| `main.go`: start as a CCaaS server when `CHAINCODE_SERVER_ADDRESS` is set, else `cc.Start()` as today | Fabric's built-in Go builder (fabric-ccenv) ships an older Go than the `go 1.27.3` directive in `go.mod`, so peer-side builds would fail; CCaaS also avoids mounting the Docker socket into peers | ~20 lines |
| `SecondsPerDay` moves from `model.go` into `timescale.go` (`//go:build !demotime`, 86400) and `timescale_demo.go` (`//go:build demotime`, 5) | Makes a full life cycle run in minutes; production build unchanged | ~10 lines |
| `chaincode/Dockerfile`, `chaincode/ccaas/*.json` | CCaaS image and package | new files |
| *(optional 11.1)* complaint key-level policy BPPA AND CAG | Report §5.4 table row COMPLAINT | ~15 lines + test |
| *(optional 11.2)* stricter award policy | Report §5.4 row AWARD; needs a design choice (open question 3) | ~15 lines + test |
| *(optional 11.3)* endorsement-time ±30 s clock-skew check | Report §8.2 time oracle; removes a README limitation | ~25 lines + test |

No other chaincode change is required: the dashboard learns tender IDs from `TenderPublished` events instead of a new `ListTenders` query.

---

## Phase overview

| Phase | Name | MVP? | Effort | What works when you stop here |
|---|---|---|---|---|
| 0 | Prerequisites | **MVP** | 0.5–1 h | Docker usable, Fabric binaries and images present |
| 1 | Fabric network (8 orgs, 7 BFT orderers, channel) | **MVP** | 5–7 h | Channel `procurement` live on 6 peers and 7 BFT orderers |
| 2 | Fabric CAs + attribute certificates | **MVP** | 2–3 h | Every user in `users.csv` has a cert carrying `role`/`bidderId` |
| 3 | Chaincode changes, CCaaS deploy, peer-CLI smoke test | **MVP** | 3–4 h | Chaincode answers on the real network; key-level policy enforced by real peers |
| 4 | Go gateway client, `pcbd` CLI, `demo.sh` v1 | **MVP** | 4–5 h | `./scripts/demo.sh` runs a full life cycle and prints flags |
| 5 | Sealed-bid tooling: encrypted packages, IPFS, 3-of-5 threshold opening | Extension | 4–6 h | Bids opened by TOC quorum from encrypted IPFS packages |
| 6 | Oracle simulators (bank, IBAS) + conflict-of-interest check | Extension | 2–3 h | External facts enter as signed attestations; payments event-driven |
| 7 | REST API + public transparency dashboard | Extension | 3–4 h | Browser view of tenders, flags, seal roots, inclusion check |
| 8 | End-to-end scenario tests (all flags, SBE, BFT f=2) | Extension (strongly recommended) | 4–6 h | `go test -tags e2e` proves R0–R17 and every flag on the live network |
| 9 | Performance (Go load generator; Caliper optional) | Extension | 2–3 h | Measured TPS/latency table for the report |
| 10 | Docs, demo script final, report and README updates | Extension (do after whatever phase you stop at) | 1–2 h | Report and README describe the deployed system truthfully |
| 11 | Optional design hardening (pick items) | Optional | 1–3 h each | Closes specific README limitations |

**MVP path = Phases 0–4** (about 15–20 hours of work). After Phase 4 the user has a runnable, one-command demo on a real multi-org BFT network. Each later phase is independent enough to stop after, except that Phase 7 uses Phase 4's client and Phase 8 benefits from Phases 5–6. Phase 10 should run after whichever phase is the last one built.

Honest timing note: the report is due today (5 Nov 2026). The MVP will not fit into the remaining hours of today; see Open question 1.

---

## Phase 0: Prerequisites

**Goal:** Docker usable without sudo, Fabric 3.x binaries and images installed outside the repo, Kubo/CouchDB/alpine images pulled.

**Files:** none in the repo. Installs into `~/fabric/`.

### Task 0.1: Verify and install prerequisites (user runs the sudo line)

- [ ] **Step 1 (user, needs sudo): give `bot13` Docker access**

```bash
sudo usermod -aG docker bot13
# then log out and back in (or: newgrp docker in the current shell)
```

- [ ] **Step 2: Verify Docker**

Run: `docker run --rm hello-world | grep -m1 "Hello from Docker"`
Expected: `Hello from Docker!`

- [ ] **Step 3: Install Fabric binaries, samples and images**

```bash
mkdir -p ~/fabric && cd ~/fabric
curl -sSLO https://raw.githubusercontent.com/hyperledger/fabric/main/scripts/install-fabric.sh && chmod +x install-fabric.sh
./install-fabric.sh --fabric-version 3.1.1 docker samples binary
```

If `3.1.1` is not the newest 3.x, use the newest 3.x patch release (must be ≥ 3.0.0 for BFT). Let the script choose the matching CA version and record both in `network/.env` in Phase 1.

- [ ] **Step 4: Verify binaries**

Run: `export PATH=~/fabric/fabric-samples/bin:$PATH; peer version | grep Version; orderer version | grep Version; osnadmin --help >/dev/null && echo osnadmin-ok; fabric-ca-client version | grep Version; configtxgen --version`
Expected: peer and orderer `Version: v3.x.y`, `osnadmin-ok`, fabric-ca-client `v1.5.x`.

- [ ] **Step 5: Verify images and the CCaaS builder inside the peer image**

Run: `docker images --format '{{.Repository}}:{{.Tag}}' | grep -E 'hyperledger/fabric-(peer|orderer|ca)' ; docker run --rm hyperledger/fabric-peer:3.1.1 ls /opt/hyperledger/ccaas_builder/bin`
Expected: peer, orderer, ca images listed; `build detect release` printed.

- [ ] **Step 6: Pull the remaining images**

Run: `docker pull couchdb:3.3 && docker pull ipfs/kubo:release && docker pull alpine:3.20`
Expected: three `Status: Downloaded newer image` or `Image is up to date` lines.

- [ ] **Step 7 (optional, only for Caliper in Phase 9): install Node 20 LTS** via `nvm` (`curl -o- https://raw.githubusercontent.com/nvm-sh/nvm/v0.40.3/install.sh | bash && nvm install 20`). Verify `node --version` → `v20.x`.

**Done-criteria:** Steps 2, 4, 5, 6 produce the expected output.

**Risks:** Docker group change needs a new login session (agents running in an old shell still see `permission denied`; restart the Claude session). `install-fabric.sh` default branch may change; if the URL 404s use the `release-3.1` branch path. Some Fabric 3.x images are multi-arch; on x86_64 no issue.

**Effort:** 0.5–1 h (mostly downloads, ~2 GB).

**How to dispatch:** User does Step 1 personally (sudo). Then the main session can run Steps 2–6 itself (they are commands, not code); no coder needed.

---

## Phase 1: Fabric network matching the report topology

**Goal:** 7 BFT orderers and 6 peers up, channel `procurement` created from a genesis block via `osnadmin`, all peers joined, anchor peers set, service discovery returning all 6 peers.

**Files:**
- Create: `network/.env`, `network/env.sh`, `network/network.sh`, `network/crypto-config.yaml`, `network/configtx.yaml`, `network/compose/compose-net.yaml`, `network/scripts/crypto.sh`, `network/scripts/channel.sh`
- Modify: `.gitignore` (add `network/organizations/`, `network/channel-artifacts/`, `chaincode/build/`, `app/bin/`, `.pcbd/`, `opening-shares/`, `perf/results/*.csv`)
- Must not change: anything under `chaincode/`, `report/`, `submission/`
- Reference (copy patterns, do not vendor): `~/fabric/fabric-samples/test-network/bft-config/configtx.yaml`, `test-network/compose/compose-bft-test-net.yaml`, `test-network/scripts/orderer.sh`, `test-network/organizations/cryptogen/*.yaml`

**Interfaces:**
- Produces: `./network/network.sh up` (crypto + containers), `./network/network.sh channel`, `./network/network.sh down` (containers, volumes and generated material removed). `source network/env.sh; setPeerEnv <orgkey>` sets `CORE_PEER_LOCALMSPID`, `CORE_PEER_ADDRESS=localhost:<port>`, `CORE_PEER_TLS_ENABLED=true`, `CORE_PEER_TLS_ROOTCERT_FILE`, `CORE_PEER_MSPCONFIGPATH` (org Admin by default; `setPeerEnv lged pe1` selects a user). Also exports `ORDERER_CA` (BPPA orderer TLS CA), `CHANNEL=procurement`, `CC_NAME=procurechain`, `NETWORK_DIR`.

### Task 1.1: Crypto material and channel configuration

- [ ] **Step 1:** Write `network/crypto-config.yaml` with the 7 `OrdererOrgs` (one `orderer` spec each) and 8 `PeerOrgs` from the tables above. `Template.Count: 1` for bppa, bcc, cag, acc, civil, lged; `Count: 0` for bb and finance; `Users.Count: 0` (users come from the CA in Phase 2). `EnableNodeOUs: true` everywhere. SANS include `localhost` and `127.0.0.1`.
- [ ] **Step 2:** Write `network/configtx.yaml`: 15 organisation entries (8 app orgs with `AnchorPeers` for the 6 peer orgs, 7 orderer orgs with `OrdererEndpoints`), `Capabilities` Channel/Orderer/Application `V3_0`, the policies listed in "Channel policies" above, `Orderer.OrdererType: BFT`, `BatchTimeout: 1s`, `BatchSize.MaxMessageCount: 50`, `ConsenterMapping` with IDs 1–7 (Host, Port, MSPID, ClientTLSCert, ServerTLSCert, Identity = orderer signcert), `SmartBFT` options copied from the fabric-samples BFT config, and one profile `ProcurementChannel` (application group = the 8 app orgs, orderer group = the 7 orderer orgs).
- [ ] **Step 3:** Write `network/scripts/crypto.sh` that runs `cryptogen generate --config=crypto-config.yaml --output=organizations` only if `organizations/` is absent, then `configtxgen -profile ProcurementChannel -outputBlock channel-artifacts/procurement.block -channelID procurement` with `FABRIC_CFG_PATH=network/`.
- [ ] **Step 4: Verify**

Run: `cd network && ./scripts/crypto.sh && configtxgen -inspectBlock channel-artifacts/procurement.block 2>/dev/null | jq -r '.data.data[0].payload.data.config.channel_group.groups.Orderer.values.ConsensusType.value.type, (.data.data[0].payload.data.config.channel_group.groups.Application.groups|keys|length), (.data.data[0].payload.data.config.channel_group.groups.Orderer.groups|keys|length)'`
Expected:
```
BFT
8
7
```
Also: `configtxgen -inspectBlock channel-artifacts/procurement.block 2>/dev/null | grep -c '"id":'` inside the consenter mapping section shows 7 consenters (if the JSON key differs in the installed version, `grep -o consenter_mapping` must match and the array must have 7 entries).

### Task 1.2: Containers, channel join, anchor peers

- [ ] **Step 1:** Write `network/compose/compose-net.yaml`: 7 orderer services (`hyperledger/fabric-orderer:${FABRIC_VERSION}`, `ORDERER_GENERAL_BOOTSTRAPMETHOD=none`, `ORDERER_CHANNELPARTICIPATION_ENABLED=true`, admin listener on `:<x>053` with mutual TLS, cluster TLS from the orderer's own TLS certs), 6 peer services (`CORE_PEER_GOSSIP_EXTERNALENDPOINT` and `CORE_PEER_GOSSIP_BOOTSTRAP` set to self, `CORE_PEER_GATEWAY_ENABLED=true`, `CORE_LEDGER_STATE_STATEDATABASE=CouchDB` only on peer0.bppa with `couchdb.bppa`), all on network `pcbd`, ports bound to `127.0.0.1`. Copy environment blocks from `compose-bft-test-net.yaml`.
- [ ] **Step 2:** Write `network/env.sh` (`setPeerEnv`, exports above) and `network/scripts/channel.sh`: `osnadmin channel join` for each of the 7 orderers (`-o localhost:<x>053`, orderer TLS CA, orderer TLS client cert/key as in fabric-samples `scripts/orderer.sh`), then `peer channel join -b channel-artifacts/procurement.block` for each of the 6 peers, retrying up to 5 times with 2 s sleep.
- [ ] **Step 3:** Write `network/network.sh` with subcommands `up` (crypto.sh, `docker compose -f compose/compose-net.yaml up -d`), `channel` (channel.sh), `down` (`docker compose ... down -v --remove-orphans` for every compose file, remove `organizations/`, `channel-artifacts/`, CCaaS container and dev images). Unknown subcommand prints usage and exits 1.
- [ ] **Step 4: Verify containers**

Run: `./network/network.sh up && docker ps --format '{{.Names}}' | grep -cE '^(orderer\.ord-|peer0\.)'`
Expected: `13`

- [ ] **Step 5: Verify channel on orderers and peers**

Run: `./network/network.sh channel && source network/env.sh && for o in bppa bcc cag acc civil bb finance; do osnList $o | jq -r .consensusRelation; done | sort | uniq -c`
Expected: `      7 consenter` (`osnList <orgkey>` is a helper in `env.sh` that runs `osnadmin channel list --channelID procurement` against that orderer's admin port with its TLS CA and admin client cert/key).

Run: `for p in bppa bcc cag acc civil lged; do setPeerEnv $p; peer channel getinfo -c procurement | grep -o '"height":[0-9]*'; done`
Expected: six lines `"height":1` (or higher).

- [ ] **Step 6: Verify gossip/discovery sees all peers**

Run: `setPeerEnv bppa; discover --peerTLSCA $CORE_PEER_TLS_ROOTCERT_FILE --userKey $CORE_PEER_MSPCONFIGPATH/keystore/priv_sk --userCert $CORE_PEER_MSPCONFIGPATH/signcerts/*.pem --MSP BPPAMSP peers --channel procurement --server localhost:7051 | jq length`
Expected: `6` (allow up to 30 s after join for gossip to converge; anchor peers come from the genesis block).

- [ ] **Step 7: Verify teardown**

Run: `./network/network.sh down && docker ps -a --format '{{.Names}}' | grep -cE 'pcbd|orderer\.ord-|peer0\.' ; ls network/organizations 2>&1`
Expected: `0` and `No such file or directory`.

**Done-criteria:** Task 1.1 Step 4 and Task 1.2 Steps 4–7 give the expected outputs. `git status` shows no generated material.

**Risks/pitfalls:**
- BFT config: Fabric v3 needs `ConsenterMapping` with each orderer's **Identity** (signcert) as well as TLS certs, and `BlockValidation` = `ImplicitOrderer SMARTBFT`; a Raft-style config silently fails at `osnadmin join`. Copy the sample exactly and only change names/ports.
- An org appearing with both orderer and peer roles would need one CA for both; this plan avoids that with separate `*OrdererMSP` orgs.
- `Count: 0` peer orgs: if cryptogen in the installed version rejects `Count: 0`, use `Specs: []` and confirm the org still gets `msp/` and an `Admin@` user.
- Peers need `CORE_PEER_GOSSIP_EXTERNALENDPOINT` or discovery returns only the local peer, and the Gateway (Phase 4) cannot find LGED for key-level endorsement.
- RAM: about 13 containers plus CouchDB; if `docker stats` shows memory pressure, stop other apps. Do not reduce the orderer count without updating report claims.
- Hostname resolution from the host: always connect to `localhost:<port>` with the TLS hostname override where the CLI needs it (`--ordererTLSHostnameOverride`); certificates include `localhost` in SANs.

**Effort:** 5–7 h (the hardest phase; most time goes to configtx/compose debugging).

**How to dispatch (coder, sonnet):** "Implement Phase 1 of docs/IMPLEMENTATION_PLAN.md. Scope: `network/**`, `.gitignore`. Do not touch chaincode/, report/, app/. Use the names/ports/policies tables in the plan verbatim; copy BFT and compose patterns from ~/fabric/fabric-samples/test-network (bft-config, compose-bft-test-net.yaml, scripts/orderer.sh). Done when Task 1.1 Step 4 and Task 1.2 Steps 4–7 print the expected output; paste those outputs in your report. Update TASKS.md." If the coder is stuck on BFT/osnadmin errors for more than one attempt, send the logs (`docker logs orderer.ord-bppa.pcbd.bd`) to the `debugger` subagent.

---

## Phase 2: Fabric CA per organisation and attribute certificates

**Goal:** Each org runs a Fabric CA that signs with the org's cryptogen CA key, and every user in `network/users.csv` is enrolled with `role` and (for bidders) `bidderId` in the certificate.

**Files:**
- Create: `network/users.csv` (content above), `network/compose/compose-ca.yaml`, `network/scripts/enroll.sh`
- Modify: `network/network.sh` (add `enroll` subcommand; `up` also starts CAs), `network/env.sh` (helper `userMSP <org> <user>` printing the MSP path)

**Interfaces:**
- Consumes: Phase 1 `organizations/peerOrganizations/<domain>/ca/{ca.<domain>-cert.pem,priv_sk}`.
- Produces: `network/organizations/peerOrganizations/<domain>/users/<user>@<domain>/msp/{signcerts/cert.pem,keystore/*_sk,cacerts/*.pem}` for every row of `users.csv`. Later phases address an identity as `org/user`.

### Task 2.1: CA servers and enrollment

- [ ] **Step 1:** Write `compose-ca.yaml`: 8 `hyperledger/fabric-ca:${CA_VERSION}` services `ca.<domain>`, `FABRIC_CA_SERVER_CA_CERTFILE`/`KEYFILE` pointing at the mounted cryptogen `ca/` folder, `FABRIC_CA_SERVER_TLS_ENABLED=false`, bootstrap `-b admin:adminpw`, port `127.0.0.1:<x>054`.
- [ ] **Step 2:** Write `enroll.sh`: for each org, enroll the CA admin into `organizations/fabric-ca-admins/<org>/`; for each `users.csv` row, `fabric-ca-client register --id.name <user> --id.secret <user>pw --id.type client --id.attrs 'role=<ROLE>:ecert[,bidderId=<ID>:ecert]'` (skip `--id.attrs` when role is empty), then `fabric-ca-client enroll -u http://<user>:<user>pw@localhost:<x>054 -M <user MSP path>`. Idempotent: a user whose `signcerts/cert.pem` exists is skipped. Accept an optional `--bench N` flag that adds `bppa,bench<i>,BIDDER,B1<ii>` for i=0..N-1 (used in Phase 9).
- [ ] **Step 3: Verify attributes in a bidder cert**

Run: `./network/network.sh enroll && openssl x509 -noout -text -in "$(source network/env.sh; userMSP bppa bidder1)/signcerts/cert.pem" | grep -o '"attrs":{[^}]*}'`
Expected: a line containing `"role":"BIDDER"` and `"bidderId":"B001"`.

- [ ] **Step 4: Verify every user**

Run: `tail -n +1 network/users.csv | while IFS=, read o u r b; do f=$(source network/env.sh; userMSP $o $u)/signcerts/cert.pem; [ -f "$f" ] || echo MISSING $o/$u; [ -z "$r" ] || openssl x509 -noout -text -in $f | grep -q "\"role\":\"$r\"" || echo BADROLE $o/$u; done; echo checked`
Expected: only `checked`.

- [ ] **Step 5: Verify cert chains to the channel MSP root**

Run: `openssl verify -CAfile network/organizations/peerOrganizations/lged.pcbd.bd/msp/cacerts/*.pem "$(source network/env.sh; userMSP lged pe1)/signcerts/cert.pem"`
Expected: `...cert.pem: OK`

**Done-criteria:** Steps 3–5 as expected; `docker ps | grep -c 'ca\.'` → `8`.

**Risks/pitfalls:** Without `:ecert` the attribute is not in the enrollment cert by default and every role check fails with "role" errors. `--id.type client` is required so NodeOUs classify the identity as `client` (needed for `.member` policies and gateway). A CA restarted with a fresh volume but the same CA key is fine; a CA started **before** `crypto.sh` ran creates its own self-signed root and all user certs become untrusted, so `network.sh up` must run crypto first. CA TLS off is a deliberate localhost-only scale-down.

**Effort:** 2–3 h.

**How to dispatch:** "Implement Phase 2 of docs/IMPLEMENTATION_PLAN.md. Scope: `network/**`. Users and roles exactly as `network/users.csv` in the plan. Done when Task 2.1 Steps 3–5 print the expected output. Update TASKS.md."

---

## Phase 3: Chaincode changes, CCaaS deployment, peer-CLI smoke test

**Goal:** The existing chaincode runs on the live network as a CCaaS container, with the chaincode-level policy BPPA AND BCC, and a smoke test proves that roles from real certificates and the TENDER key-level policy are enforced by real peers.

**Files:**
- Modify: `chaincode/main.go`, `chaincode/model.go` (delete only the `SecondsPerDay = int64(86400)` line in the rule-constants block)
- Create: `chaincode/timescale.go`, `chaincode/timescale_demo.go`, `chaincode/timescale_test.go`, `chaincode/main_test.go`, `chaincode/Dockerfile`, `chaincode/ccaas/metadata.json`, `chaincode/ccaas/connection.json`, `network/compose/compose-cc.yaml`, `network/scripts/deploy-cc.sh`, `network/scripts/smoke.sh`
- Modify: `network/network.sh` (subcommands `deploy [demo|real]`, `smoke`)
- Must not change: any other chaincode logic, `contract_test.go`, `fakes_test.go`

**Interfaces:**
- Produces: `func serverFromEnv(getenv func(string) string, cc shim.Chaincode) *shim.ChaincodeServer` in `main.go` (nil when `CHAINCODE_SERVER_ADDRESS` is empty). Image tags `procurechain-ccaas:demo` (built with `-tags demotime`) and `procurechain-ccaas:real`. `./network/network.sh deploy demo` leaves the chaincode committed at sequence 1. `setPeerEnv` + `peer chaincode invoke` patterns in `smoke.sh` are reused by later shell scripts.

### Task 3.1: Demo time scale via build tag

- [ ] **Step 1: Write the failing test** `chaincode/timescale_test.go` (`//go:build !demotime`):

```go
func TestProductionDayIs86400(t *testing.T) {
	if SecondsPerDay != 86400 { t.Fatalf("SecondsPerDay = %d", SecondsPerDay) }
	if MinTenderPeriod["OTM"] != 28*86400 { t.Fatal("OTM period changed") }
}
```

- [ ] **Step 2:** Run `cd chaincode && go test -buildvcs=false -run TestProductionDayIs86400 ./...` → PASS already (constant still in model.go). This test guards the move.
- [ ] **Step 3:** Delete the `SecondsPerDay` line from `model.go`; create `timescale.go` (`//go:build !demotime`, `const SecondsPerDay = int64(86400)`) and `timescale_demo.go` (`//go:build demotime`, `const SecondsPerDay = int64(5)`, comment: "demo build only: 1 day = 5 s").
- [ ] **Step 4: Verify**

Run: `go test -buildvcs=false ./... -cover && go vet -tags demotime ./... && go build -tags demotime -buildvcs=false -o /dev/null . && gofmt -l .`
Expected: `ok  procurechain ... coverage: 83.x%` (≥83%), vet silent, build silent, gofmt prints nothing.

### Task 3.2: CCaaS server mode

- [ ] **Step 1: Write the failing test** `chaincode/main_test.go`:

```go
func TestServerFromEnv(t *testing.T) {
	env := map[string]string{}
	get := func(k string) string { return env[k] }
	if serverFromEnv(get, nil) != nil { t.Fatal("expected nil without CHAINCODE_SERVER_ADDRESS") }
	env["CHAINCODE_SERVER_ADDRESS"] = "0.0.0.0:9999"; env["CHAINCODE_ID"] = "procurechain_1.0:abc"
	s := serverFromEnv(get, nil)
	if s == nil || s.Address != "0.0.0.0:9999" || s.CCID != "procurechain_1.0:abc" || !s.TLSProps.Disabled { t.Fatalf("bad server %+v", s) }
}
```

- [ ] **Step 2:** Run `go test -buildvcs=false -run TestServerFromEnv ./...` → FAIL (`undefined: serverFromEnv`).
- [ ] **Step 3:** Implement `serverFromEnv` in `main.go` and call it from `main`: non-nil → `server.Start()`, nil → `cc.Start()` (current behaviour). TLS between peer and chaincode is disabled (both on the private Docker network; documented scale-down).
- [ ] **Step 4:** Run full `go test -buildvcs=false ./... -cover` → `ok`, coverage ≥ 83%.

### Task 3.3: Image, package, install, approve, commit

- [ ] **Step 1:** `chaincode/Dockerfile`: `FROM alpine:3.20`, copy a prebuilt static binary `build/procurechain`, `ENTRYPOINT ["/procurechain"]`. `deploy-cc.sh` builds the binary on the host: `CGO_ENABLED=0 go build -buildvcs=false [-tags demotime] -o build/procurechain .` then `docker build -t procurechain-ccaas:<demo|real> chaincode/`. (Building on the host avoids depending on a `golang:1.27` image.)
- [ ] **Step 2:** `chaincode/ccaas/connection.json` = `{"address":"procurechain-ccaas:9999","dial_timeout":"10s","tls_required":false}`; `metadata.json` = `{"type":"ccaas","label":"procurechain_1.0"}`. `deploy-cc.sh` packages them (`code.tar.gz` holding connection.json, then outer tar with metadata.json + code.tar.gz) into `network/channel-artifacts/procurechain.tar.gz`.
- [ ] **Step 3:** `deploy-cc.sh` then: `peer lifecycle chaincode install` on the 6 peers; read the package ID with `peer lifecycle chaincode calculatepackageid`; start `compose-cc.yaml` with `CHAINCODE_ID=<package id>`, `CHAINCODE_SERVER_ADDRESS=0.0.0.0:9999`, image tag per mode; `approveformyorg` for the 6 peer orgs with `--signature-policy "AND('BPPAMSP.peer','BCCMSP.peer')" --sequence 1 --version 1.0`; `checkcommitreadiness`; `commit` with `--peerAddresses` of all 6 peers. If the chaincode is already committed at sequence 1 with the same package ID, only (re)start the container (idempotent re-run).
- [ ] **Step 4: Verify**

Run: `./network/network.sh deploy demo && source network/env.sh && setPeerEnv civil && peer lifecycle chaincode querycommitted -C procurement -n procurechain`
Expected: `Version: 1.0, Sequence: 1, Endorsement Plugin: escc, Validation Plugin: vscc, Approvals: [ACCMSP: true, BCCMSP: true, BPPAMSP: true, CAGMSP: true, CivilMSP: true, LGEDMSP: true]`

### Task 3.4: Smoke test through the peer CLI

`smoke.sh` uses user identities (`setPeerEnv <org> <user>`), `--waitForEvent`, and prints `PASS <name>` / `FAIL <name>`; exits non-zero on any FAIL. Times use `now=$(date +%s)` and the demo day `D=5`.

- [ ] **Step 1:** Write `smoke.sh` with these checks, in order:
  1. `register`: `bppa/registrar1` invokes `RegisterBidder B001 <sha256 of "REG-B001"> <sha256 of bidder1 cert DER>` endorsed by bppa+bcc → status `VALID`.
  2. `wrong-role`: `bppa/bidder1` invokes `RegisterBidder B999 ...` → error output contains `role`.
  3. `publish`: `lged/pe1` invokes `PublishTender SMOKE-1 "Smoke road" RFQ <hash> <estimate commitment for 1000000> 10000 1 $((now+8*D+5)) $((now+9*D+5))` endorsed by bppa+bcc → `VALID` (new key: chaincode-level policy applies).
  4. `query`: `civil/public` `peer chaincode query ... GetTender SMOKE-1` → JSON with `"status":"PUBLISHED"` and `"peMSP":"LGEDMSP"`.
  5. `sbe-reject`: `lged/pe1` invokes `AmendTender SMOKE-1 <hash2> $((closing+2*D)) <hash3>` endorsed by **bppa+bcc only** → `committed with status (ENDORSEMENT_POLICY_FAILURE)`.
  6. `sbe-accept`: same call endorsed by **lged+bppa** → `committed with status (VALID)`; `GetTender` shows `"version":2`.
- [ ] **Step 2: Verify**

Run: `./network/network.sh smoke`
Expected: six `PASS` lines, exit code 0.

**Done-criteria:** Task 3.1 Step 4, Task 3.3 Step 4 and Task 3.4 Step 2 as expected.

**Risks/pitfalls:**
- `go.mod` says `go 1.27.3`: do not switch to the classic Go builder (fabric-ccenv), its Go is older and the build fails; CCaaS is the fix.
- Package ID changes whenever `connection.json`/label change; a stale CCaaS container with an old `CHAINCODE_ID` makes every invoke fail with "could not launch chaincode". `deploy` must recreate the container with the current ID.
- Peer CLI with a user identity needs `cacerts/` in the user's MSP folder (fabric-ca-client writes it). If the peer CLI complains about a missing `config.yaml`, copy the org's `msp/config.yaml` into the user MSP folder in `enroll.sh`.
- Key-level policy: a tx that writes both a TENDER key and a BID key needs the union (LGED, BPPA, BCC). The smoke test deliberately uses a tender with no bids.
- Timestamp: the peer CLI stamps the proposal with host time; containers share the host clock, so no skew.
- contractapi arguments are strings; `[]string` parameters (FinalizeEvaluation) are passed as a JSON array string (`'[]'`).

**Effort:** 3–4 h.

**How to dispatch:** "Implement Phase 3 of docs/IMPLEMENTATION_PLAN.md. Scope: `chaincode/main.go`, `chaincode/model.go` (only remove the SecondsPerDay line), new `chaincode/timescale*.go`, `chaincode/main_test.go`, `chaincode/Dockerfile`, `chaincode/ccaas/**`, `network/**`. Use TDD for Tasks 3.1–3.2 (skills: test-driven-development, verification-before-completion). No other chaincode logic changes. Done when `go test ./... -cover` ≥83% and `./network/network.sh smoke` prints 6 PASS lines. Update TASKS.md."

---

## Phase 4: Go gateway client, `pcbd` CLI, one-command demo v1 (end of MVP)

**Goal:** A Go client library and CLI drive every chaincode function through the Fabric Gateway with the right user identity, and `./scripts/demo.sh` runs a complete life cycle from an empty machine state to `PAID`, printing the flags.

**Files:**
- Create: `app/go.mod` (module `pcbd`, `go 1.27.3`), `app/internal/fabric/{orgs.go,session.go,errors.go,session_test.go}`, `app/internal/sealed/{commitment.go,commitment_test.go,secret.go,secret_test.go}`, `app/cmd/pcbd/main.go`, `scripts/demo.sh`
- Must not change: `chaincode/`, `network/` except adding `network.sh all` if convenient (optional)

**Interfaces:**
- Produces (`app/internal/fabric`):
  - `type Org struct { Key, MSPID, Domain, PeerEndpoint, PeerHost string }`; `var Orgs map[string]Org` (8 entries, values from the names table; bb and finance have empty `PeerEndpoint`).
  - `func Connect(networkDir, user string) (*Session, error)` — `user` is `"org/name"`; loads cert + key from the user MSP path; connects to the org's own peer, or to `peer0.bppa` when the org has none.
  - `func (s *Session) Submit(fn string, args ...string) ([]byte, error)`
  - `func (s *Session) SubmitWithOrgs(orgs []string, fn string, args ...string) ([]byte, error)` (forces endorsing MSPs; used for negative SBE tests)
  - `func (s *Session) Evaluate(fn string, args ...string) ([]byte, error)`
  - `func (s *Session) Events(ctx context.Context, startBlock uint64) (<-chan *client.ChaincodeEvent, error)`
  - `func (s *Session) Close()`
  - `func ErrorMessage(err error) string` — flattens gateway gRPC status details into one string that contains the chaincode's error text (so tests can assert `"role"`, `"closed"`, ...).
- Produces (`app/internal/sealed`):
  - `func BidCommitment(tenderID, bidderID string, price int64, salt string) string`
  - `func EstimateCommitment(tenderID string, estimate int64, salt string) string`
  - `func NewSalt() (string, error)` (32 bytes from `crypto/rand`, hex)
  - `type Secret struct { TenderID, BidderID string; Price int64; Salt, Commitment, PackageCID string }`
  - `func SaveSecret(dir string, s Secret, force bool) error` (file `<dir>/<tender>-<bidder>.json`, mode 0600; error `secret already exists` when present and `!force`), `func LoadSecret(dir, tenderID, bidderID string) (Secret, error)`
- CLI (`pcbd`), global flags `--network <dir>` (default `./network`), `--as org/user`, `--secrets <dir>` (default `./.pcbd`):
  - `pcbd invoke <Fn> [args...]` → prints the result or `ERROR: <ErrorMessage>` and exits 1
  - `pcbd query <Fn> [args...]` → prints the JSON result
  - `pcbd commit-estimate --tender T --estimate E` → saves an estimate secret (bidder field `ESTIMATE`), prints the commitment
  - `pcbd commit-bid --tender T --price P` → bidder ID read from the `--as` cert's `bidderId` attribute; saves the secret, prints the commitment
  - `pcbd reveal --tender T [--bidder B]` → loads the secret, invokes `RevealBid`, prints the returned status
  - `pcbd verify-bid --tender T --commitment C` → `GetInclusionProof` then `VerifyInclusion`, prints `included: true|false`
  - `pcbd flags T` → one line per flag `CODE subject detail`

### Task 4.1: Commitment and secret store (unit-tested, no network)

- [ ] **Step 1: Write the failing tests** `commitment_test.go`:

```go
const salt = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
func TestBidCommitmentMatchesChaincode(t *testing.T) {
	got := BidCommitment("LGED-2026-0001", "B001", 950000, salt)
	if got != "519935d34ba3ea8687bcafeb17d3f24350a0431225f1d23515818eba74a18933" { t.Fatal(got) }
}
func TestEstimateCommitmentMatchesChaincode(t *testing.T) {
	got := EstimateCommitment("LGED-2026-0001", 1000000, salt)
	if got != "8472ed9ca2321b6b8fe531d0379c37ff11803c22e50e2bab95c66516095b52df" { t.Fatal(got) }
}
func TestNewSaltIs64Hex(t *testing.T) { /* len 64, hex.DecodeString ok, two calls differ */ }
```
(The vectors were computed with `printf 'PCBD-BID-v1|LGED-2026-0001|B001|950000|<salt>' | sha256sum`, the exact format of `chaincode/merkle.go`.)

`secret_test.go`: `TestSaveLoadRoundTrip` (t.TempDir, file mode 0600) and `TestSealRefusesToOverwriteSecret` (second `SaveSecret` with `force=false` returns an error containing `secret already exists`; with `force=true` succeeds).

- [ ] **Step 2:** `cd app && go test ./internal/sealed/...` → FAIL (undefined).
- [ ] **Step 3:** Implement `commitment.go`, `secret.go`.
- [ ] **Step 4:** `go test ./internal/sealed/...` → PASS.

### Task 4.2: Gateway session and CLI

- [ ] **Step 1:** `go get github.com/hyperledger/fabric-gateway@latest google.golang.org/grpc@latest`. Implement `orgs.go`, `session.go` (gRPC TLS with the target peer's TLS CA and `ServerNameOverride` = `PeerHost`; `client.Connect` with `identity.NewX509Identity`, `identity.NewPrivateKeySign`, `hash.SHA256`, evaluate timeout 10 s, endorse 30 s, submit 15 s, commit-status 60 s), `errors.go`.
- [ ] **Step 2:** Unit test `session_test.go`: `TestUserMSPPath` (`"lged/pe1"` → `<dir>/organizations/peerOrganizations/lged.pcbd.bd/users/pe1@lged.pcbd.bd/msp`), `TestGatewayPeerForClientOnlyOrg` (`"bb/bank1"` → `peer0.bppa.pcbd.bd`), `TestUnknownOrgRejected`. Run `go test ./internal/fabric/...` → PASS. (Factor these as pure helpers `userMSPPath`, `gatewayOrg`; the network-touching code is covered by Phase 8.)
- [ ] **Step 3:** Implement `cmd/pcbd/main.go` (stdlib `flag`, one function per subcommand).
- [ ] **Step 4: Verify against the live network** (Phase 3 deployed):

Run: `cd app && go build -o bin/pcbd ./cmd/pcbd && ./bin/pcbd --network ../network --as civil/public query GetTender SMOKE-1 | jq -r .status`
Expected: `PUBLISHED` (or `CLOSED`... any valid status string).

Run: `./bin/pcbd --network ../network --as bppa/bidder1 invoke RegisterBidder X1 $(printf x | sha256sum | cut -c1-64) $(printf y | sha256sum | cut -c1-64); echo exit=$?`
Expected: `ERROR: ...role...` and `exit=1`.

### Task 4.3: `scripts/demo.sh` v1

- [ ] **Step 1:** Write `scripts/demo.sh` (bash, `set -euo pipefail`, prints a numbered narrative line before each step). Order:
  1. Prerequisite check (`docker info`, `peer version`, Go); clear message and exit 1 if missing.
  2. `network.sh down` (clean slate), `up`, `channel`, `enroll`, `deploy demo`; build `app/bin/pcbd`; remove `./.pcbd/`.
  3. `bppa/registrar1` registers B001–B004.
  4. Tender **DEMO-A** (RFQ, estimate 1000000 committed by `lged/pe1`, bid security 10000, minBidders 3, closing = now+8 D+10 s, opening = closing+D). Bids: B001 950000, B002 1200000, B003 700000, B004 900000. `bb/bank1` records bid security for B001–B003 (`validUntil = closing + 121 D`).
  5. Tender **DEMO-B** (RFQ, minBidders 3) with a single bid from B001.
  6. Wait until closing; `CloseTender` both; print the DEMO-A seal root; `verify-bid` for B001 prints `included: true`.
  7. Wait until opening; `lged/toc1`, `lged/toc2`, `cag/toc-cag` approve DEMO-A → `OPENED`.
  8. Reveals: B001–B003 reveal their own bids; B004 reveals with a wrong price via `pcbd invoke RevealBid DEMO-A B004 900001 <salt>` → status `INVALID`.
  9. `lged/tec1` `FinalizeEvaluation DEMO-A 1000000 <estimate salt> '[]'` → winner B003 at 700000.
  10. `lged/hope1` `ApproveAward`; wait standstill (7 D); anyone `FinalizeAward` → `AWARDED`; `bb/bank1` `RecordPerformanceSecurity DEMO-A PS-1 70000` → `CONTRACTED`.
  11. Milestone 1: `lged/eng1` and `civil/monitor1` `ApproveMilestone DEMO-A 1 <hash>` → `APPROVED`; `finance/ibas1` `RecordPayment DEMO-A 1 IBAS-1` → `PAID`.
  12. Print a summary table: tender, status, winner, and the flags from `pcbd flags`.
- [ ] **Step 2: Verify**

Run: `./scripts/demo.sh 2>&1 | tail -n 12`
Expected (order may differ inside each flag list):
```
DEMO-A  status=CONTRACTED  winner=B003 price=700000  milestone1=PAID
  flags: ABNORMALLY_LOW B003 | COMMITMENT_MISMATCH B004
DEMO-B  status=CLOSED
  flags: SINGLE_BID DEMO-B | BELOW_MIN_BIDDERS DEMO-B
DEMO COMPLETE
```
and exit code 0. Total runtime target ≤ 10 minutes including network start.

- [ ] **Step 3: Verify re-run on a dirty machine (Review Focus 5)**

Run: `./scripts/demo.sh >/dev/null 2>&1; echo first=$?; ./scripts/demo.sh >/dev/null 2>&1; echo second=$?`
Expected: `first=0` and `second=0`.

**Done-criteria:** Task 4.1 Step 4, Task 4.2 Steps 2 and 4, Task 4.3 Steps 2–3. **This is the MVP.**

**Risks/pitfalls:**
- Key-level policies with the Gateway: the Gateway learns the TENDER key policy from the chaincode interest reported by the first endorser and adds LGED automatically. If a tx fails with `ENDORSEMENT_POLICY_FAILURE` anyway, use `SubmitWithOrgs` with `LGEDMSP, BPPAMSP, BCCMSP` for tender-writing functions and note it as a finding.
- Waiting: always wait until `deadline + 1 s` by polling `date +%s`; never assume block time. With `BatchTimeout 1s` and BFT, a submit takes about 1–3 s.
- `RevealBid` returns `INVALID` without error for a bidder's own mismatch (R8); the CLI must treat that as success and print the status.
- `MONITOR` role works from any MSP (R15 only restricts PE_OFFICIAL's MSP), so `civil/monitor1` is valid.
- Do not reuse tender IDs across runs: `network.sh down` wipes the ledger, so fixed IDs are fine only because the demo always starts clean.

**Effort:** 4–5 h.

**How to dispatch:** "Implement Phase 4 of docs/IMPLEMENTATION_PLAN.md. Scope: `app/**`, `scripts/demo.sh`. Interfaces exactly as the plan's Phase 4 Interfaces block. TDD for Tasks 4.1–4.2. Done when the expected demo tail prints and two consecutive runs both exit 0. Update TASKS.md." After this phase run `code-reviewer` and `security-reviewer` in parallel per the global flow.

---

## Phase 5: Sealed-bid tooling, IPFS and 3-of-5 threshold opening

**Goal:** Implement report §4.4 and Fig 7: bid packages encrypted under a tender opening key, stored in IPFS (CID on chain), opened only by 3 of 5 key holders after R7, with the TOC revealing from the decrypted package.

**Design decision (fixed here):** Hybrid ElGamal KEM on the Ed25519 group (kyber `edwards25519` suite). Tender opening key: secret scalar `x`, public `P = xG`. Package: random scalar `r`, `K = rG`, `S = rP`, AES key `k = SHA256("PCBD-PKG-v1" || S.MarshalBinary())`, AES-256-GCM with a 12-byte random nonce and AAD `tenderID + "|" + bidderID`. Opening: holder i computes `D_i = x_i·K`; any 3 `D_i` give `S` by Lagrange interpolation in the exponent (`share.RecoverCommit`), so `x` is never reassembled. Setup uses a dealer Shamir split (`share.NewPriPoly(suite, 3, x, stream).Shares(5)`), the report's stated fallback; the dealer key is discarded after the split. DKG is Task 11.5.

The tender's `public.json` is added to IPFS and included in the tender document file whose SHA-256 is `docHash`, so the opening key is bound to the published tender without a chaincode change.

**Files:**
- Create: `app/internal/opening/{threshold.go,threshold_test.go}`, `app/internal/sealed/{pkg.go,pkg_test.go}`, `app/internal/ipfs/{kubo.go,kubo_test.go}`, `network/compose/compose-ipfs.yaml`
- Modify: `app/cmd/pcbd/main.go` (new subcommands), `network/network.sh` (`up` also starts IPFS), `scripts/demo.sh` (DEMO-A uses encrypted packages and TOC reveal for one bidder)

**Interfaces:**
- `app/internal/opening`:
  - `type PublicKey struct { TenderID string; Threshold, N int; Pub string /*hex*/ }`
  - `type Share struct { TenderID, Holder string; Index int; Scalar string /*hex*/ }`
  - `type Partial struct { TenderID, Holder string; Index int; D string /*hex point*/ }`
  - `func Generate(tenderID string, holders []string, t int) (PublicKey, []Share, error)` (error unless `1 < t <= len(holders)`)
  - `func PartialDecrypt(s Share, k []byte /*K point bytes*/) (Partial, error)`
  - `func Combine(pub PublicKey, k []byte, parts []Partial) ([]byte /*S bytes*/, error)` (errors: fewer than `t`, duplicate `Index`, tender mismatch)
- `app/internal/sealed`:
  - `type Package struct { V int; TenderID, BidderID, K, Nonce, CT string }` (JSON, hex fields)
  - `type Plain struct { TenderID, BidderID string; Price int64; Salt string }`
  - `func Encrypt(pub opening.PublicKey, p Plain) (Package, error)`
  - `func DecryptWithS(pkg Package, s []byte) (Plain, error)` (GCM auth failure → error `package authentication failed`)
- `app/internal/ipfs`: `type Kubo struct{ API string }`; `func (k Kubo) Add(data []byte) (cid string, err error)` (`POST /api/v0/add?cid-version=1&pin=true`), `func (k Kubo) Cat(cid string) ([]byte, error)` (`POST /api/v0/cat?arg=<cid>`).
- CLI additions:
  - `pcbd opening keygen --tender T --holders lged/toc1,bppa/toc-bppa,cag/toc-cag,acc/toc-acc,bcc/toc-bcc --threshold 3 --out opening-shares/T` → writes `public.json` and `share-<org>-<user>.json` (0600)
  - `pcbd tender doc --tender T --title ... --opening-pub opening-shares/T/public.json` → builds `tender.json` (title, method, opening public key, list of attachment CIDs), adds it to IPFS, prints `docHash` (SHA-256 of the exact bytes) and CID
  - `pcbd bid seal --tender T --price P --pub <public.json>` → new salt, commitment, encrypted package added to IPFS, secret saved (Review Focus 1), prints commitment and CID; `pcbd bid submit --tender T` → `SubmitBid(T, commitment, cid)` from the saved secret
  - `pcbd opening partial --tender T --bidder B --share <file>` → refuses unless `GetTender` status is `OPENED` (or later), fetches the package by the bid's CID, prints a `Partial` JSON
  - `pcbd opening reveal --tender T --bidder B --partials p1.json,p2.json,p3.json` (run `--as` a TOC member) → combine, decrypt, check that the recomputed commitment equals the on-chain commitment, then `RevealBid`

### Task 5.1: Threshold opening library

- [ ] **Step 1: Write the failing tests** `threshold_test.go`:
  - `TestAnyThreeOfFiveRecoverS`: for all 10 three-element subsets of 5 partials, `Combine` returns the same `S` as `r·P` computed directly.
  - `TestCombineNeedsThreshold`: 2 partials → error containing `need 3`.
  - `TestCombineRejectsDuplicateIndex`: partials with indexes {1,1,2} → error containing `duplicate`.
  - `TestGenerateRejectsBadThreshold`: t=1 and t=6 with 5 holders → error.
- [ ] **Step 2:** `go get go.dedis.ch/kyber/v4@latest`; run `go test ./internal/opening/...` → FAIL.
- [ ] **Step 3:** Implement `threshold.go` with `edwards25519.NewBlakeSHA256Ed25519()`; `share.PubShare{I: Index, V: D}` and `share.RecoverCommit(suite, pubShares, t, n)`. Indexes stored 0-based as kyber uses.
- [ ] **Step 4:** `go test ./internal/opening/...` → PASS.

### Task 5.2: Encrypted bid package

- [ ] **Step 1: Write the failing tests** `pkg_test.go`: `TestEncryptThenThresholdDecrypt` (Generate, Encrypt, three PartialDecrypt, Combine, DecryptWithS → equal Plain), `TestTamperedCiphertextFails` (flip one CT byte → `package authentication failed`), `TestWrongBidderAADFails` (change `BidderID` in the package → error).
- [ ] **Step 2:** Run → FAIL. **Step 3:** Implement `pkg.go`. **Step 4:** Run → PASS. (`TestSealRefusesToOverwriteSecret` already exists from Task 4.1.)

### Task 5.3: IPFS client and container

- [ ] **Step 1:** `compose-ipfs.yaml`: service `ipfs` (`ipfs/kubo:${KUBO_VERSION}`), ports `127.0.0.1:5001:5001` only (no public gateway), volume `ipfs-data`.
- [ ] **Step 2:** `kubo_test.go` with `httptest.Server` fakes: `TestAddParsesHash` (fake returns `{"Name":"x","Hash":"bafy...","Size":"3"}` → cid), `TestCatReturnsBody`, `TestAddHTTPErrorSurfaced` (500 → error). Implement, run → PASS.
- [ ] **Step 3: Verify live**

Run: `./network/network.sh up >/dev/null; echo hello > /tmp/pcbd-h.txt; cid=$(curl -s -X POST -F file=@/tmp/pcbd-h.txt 'http://127.0.0.1:5001/api/v0/add?cid-version=1' | jq -r .Hash); curl -s -X POST "http://127.0.0.1:5001/api/v0/cat?arg=$cid"`
Expected: `hello`

### Task 5.4: CLI wiring and demo update

- [ ] **Step 1:** Add the CLI subcommands above. `opening partial` must print `ERROR: tender T is CLOSED, opening needs OPENED` and exit 1 before R7 completes.
- [ ] **Step 2:** Update `demo.sh`: DEMO-A gets `opening keygen` + `tender doc` (docHash from IPFS doc); all four bids use `bid seal`/`bid submit`; after `OPENED`, B001–B003 self-reveal, and **B004 is revealed by the TOC** from three partials (`lged/toc1`, `bppa/toc-bppa`, `cag/toc-cag`). Because B004 is now opened correctly, the DEMO-A flag line changes: drop `COMMITMENT_MISMATCH`, and add a fifth bidder B005 who self-reveals a wrong price to keep the mismatch demo.
- [ ] **Step 3: Verify**

Run: `./scripts/demo.sh 2>&1 | grep -E 'opening partial before OPENED|TOC revealed B004|DEMO-A|flags:'`
Expected: a line showing the refused early partial, `TOC revealed B004 price=900000`, DEMO-A summary `winner=B003`, flags `ABNORMALLY_LOW B003 | COMMITMENT_MISMATCH B005`.

**Done-criteria:** `cd app && go test ./...` → all ok; Task 5.3 Step 3; Task 5.4 Step 3.

**Risks/pitfalls:** kyber index base (0-based `I`) vs human holder numbers; keep 0-based internally. Kubo's API rejects requests without `POST`. `--cid-version=1` gives `bafy...` CIDs (≤256 chars, accepted by R3). The share files are plaintext on disk in the demo (in reality each holder's share is encrypted to their token); document this. Partial decryptions are only as safe as the holders' discipline: the CLI check of `OPENED` is a convenience, not a cryptographic guarantee; the on-chain approvals are the audit trail (as the report says).

**Effort:** 4–6 h.

**How to dispatch:** "Implement Phase 5 of docs/IMPLEMENTATION_PLAN.md. Scope: `app/**`, `network/compose/compose-ipfs.yaml`, `network/network.sh`, `network/.env`, `scripts/demo.sh`, `.gitignore`. Use the fixed crypto design in the phase intro exactly (Ed25519 group, SHA256('PCBD-PKG-v1'||S), AES-256-GCM, AAD tenderID|bidderID). TDD for 5.1–5.3. Done when `go test ./...` passes and the demo grep in 5.4 Step 3 matches. Update TASKS.md." Then `security-reviewer` on this phase specifically (crypto code).

---

## Phase 6: Oracle simulators and conflict-of-interest check

**Goal:** Implement report §8.2 oracles as runnable simulators: a bank oracle that issues guarantees and attests them as ES256 JWS before submitting R4/R14, and an IBAS oracle that listens for `PaymentRequested` events and submits R16. Plus the off-chain conflict-of-interest check from TASKS.md.

**Files:**
- Create: `app/internal/jws/{jws.go,jws_test.go}`, `app/cmd/pcbd-oracle/{main.go,bank.go,ibas.go,bank_test.go}`, `app/cmd/pcbd/coi.go`, `app/cmd/pcbd/coi_test.go`, `scripts/data/coi-relations.json`, `scripts/data/committee-DEMO-A.json`
- Modify: `app/cmd/pcbd/main.go` (register `coi`), `scripts/demo.sh` (use oracles instead of direct `bb/bank1`/`finance/ibas1` invokes)

**Interfaces:**
- `app/internal/jws`: `func Sign(key *ecdsa.PrivateKey, kid string, claims any) (string, error)` (compact, header `{"alg":"ES256","kid":kid}`, signature = 64-byte r‖s); `func Verify(pub *ecdsa.PublicKey, token string, out any) error`.
- Attestation claims: `{"iss":"BankOracleMSP","sub":"<guaranteeRef>","tenderID","bidderID","amount","validUntil","iat","exp"}` (`exp = iat + 600`).
- `pcbd-oracle bank --listen 127.0.0.1:8091 --network ../network --as bb/bank1 --log attestations.jsonl`
  - `POST /guarantees` body `{"tenderID","bidderID","amount","validUntil"}` → issues `ref` `BG-<n>`, signs JWS, appends to log, submits `RecordBidSecurity(tenderID, bidderID, ref, amount, validUntil)`; response `{"ref","jws","txStatus":"VALID"}`; duplicate `(tenderID,bidderID)` request → 409 (replay protection).
  - `POST /performance-securities` body `{"tenderID","amount"}` → `RecordPerformanceSecurity(tenderID, "PS-<n>", amount)`.
- `pcbd-oracle ibas --network ../network --as finance/ibas1 --delay 0s` → subscribes to chaincode events from the current block; on `PaymentRequested` (payload has `tenderID`, `n`), waits `--delay`, submits `RecordPayment(tenderID, n, "IBAS-<tender>-<n>")`, logs one line per payment.
- `pcbd coi --tender T --relations <file> --committee <file>` → reads `ListBids T` (refuses while tender is `PUBLISHED`), prints `CONFLICT <official> <relation> <bidderID>` lines, exit 1 if any, `no conflicts` and exit 0 otherwise. Relations file: `[{"official":"lged/tec1","bidderID":"B003","relation":"spouse-owner"}]`; committee file: `{"tenderID":"DEMO-A","members":["lged/tec1","lged/toc1",...]}`.

### Task 6.1: JWS

- [ ] Tests first: `TestSignVerifyRoundTrip`, `TestVerifyRejectsTamperedPayload`, `TestVerifyRejectsWrongKey`, `TestSignatureIs64Bytes`. Implement with stdlib (`crypto/ecdsa`, `encoding/base64.RawURLEncoding`). `go test ./internal/jws/...` → PASS.

### Task 6.2: Bank and IBAS simulators

- [ ] Tests first in `bank_test.go` with the Fabric submit behind a small interface `type submitter interface{ Submit(fn string, args ...string) ([]byte, error) }` and a fake: `TestGuaranteeSubmitsRecordBidSecurity` (asserts fn name and the 5 args), `TestDuplicateGuaranteeIs409`, `TestAttestationVerifiesWithOracleKey`. Implement. Run → PASS.
- [ ] Verify live: start `pcbd-oracle ibas` in the background during `demo.sh`; the demo step 11 now only approves the milestone and then polls `GetMilestone DEMO-A 1` until `"status":"PAID"` (timeout 60 s).

Run: `./scripts/demo.sh 2>&1 | grep -E 'bank oracle: BG-|ibas: paid'`
Expected: three `bank oracle: BG-<n> ... VALID` lines and `ibas: paid DEMO-A milestone 1 ref IBAS-DEMO-A-1`.

### Task 6.3: Conflict-of-interest check

- [ ] Tests first in `coi_test.go` on the pure function `func conflicts(members []string, rel []Relation, bidders []string) []Conflict`: `TestCOIFindsRelatedBidder`, `TestCOIIgnoresNonMembers`, `TestCOIEmpty`. Implement; wire the subcommand. Demo prints the check for DEMO-A with a relations file that relates `lged/tec1` to B003 → `CONFLICT lged/tec1 spouse-owner B003` (informational, the demo continues).

**Done-criteria:** `go test ./...` ok; demo grep in 6.2 matches; demo shows the CONFLICT line.

**Risks/pitfalls:** The chaincode does not verify the JWS (README limitation stays); the simulator demonstrates the attestation format and replay protection only. Event replay: `ibas` must start from the current block height, not 0, or it would try to pay old milestones (and fail with "not APPROVED"; handle that error as a logged skip). Use the oracle's Fabric enrollment key for JWS so the attestation is tied to the same certificate.

**Effort:** 2–3 h.

**How to dispatch:** "Implement Phase 6 of docs/IMPLEMENTATION_PLAN.md. Scope: `app/**`, `scripts/demo.sh`, `scripts/data/**`. TDD. Done when `go test ./...` passes and the demo shows the bank, ibas and CONFLICT lines. Update TASKS.md."

---

## Phase 7: REST API and public transparency dashboard

**Goal:** A read-mostly public portal (report §3.1 "read-only portal", §5.1 observer peer feeding the public portal) that shows tenders, statuses, flags, seal roots and lets anyone check an inclusion proof; plus an opt-in demo endpoint for submitting transactions.

**Files:**
- Create: `app/cmd/pcbd-api/{main.go,index.go,handlers.go,handlers_test.go}`, `app/cmd/pcbd-api/ui/{index.html,app.js,style.css}`
- Modify: `scripts/demo.sh` (start the API at the end and print the URL; `--no-api` flag to skip)

**Interfaces:**
- `pcbd-api --listen 127.0.0.1:8090 --network ../network --as civil/public [--demo-actors]`. Reads go through the **civil observer peer** (its gateway evaluates locally).
- Tender index: on start, `Events(ctx, 0)`; every `TenderPublished` event adds `tenderID`; every event updates `lastEvent[tenderID]`. In-memory, rebuilt on restart (ledger is the source of truth).
- Endpoints (JSON):
  - `GET /api/tenders` → `[{"tenderID","title","status","peMSP","closingAt","flagCount"}]` sorted by `tenderID`
  - `GET /api/tenders/{id}` → `GetTender`
  - `GET /api/tenders/{id}/bids` → `ListBids`, **except** status `PUBLISHED` → `{"count": n}` only (Review Focus 4)
  - `GET /api/tenders/{id}/flags`, `/complaints`, `/seal`
  - `GET /api/tenders/{id}/proof?commitment=C` → `GetInclusionProof`
  - `POST /api/verify` body `{"tenderID","commitment","proof"}` → `{"included": bool}` via `VerifyInclusion`
  - `GET /api/flags` → all flags across indexed tenders, sorted by `raisedAt` desc (the CAG/ACC audit queue)
  - `POST /api/tx/{fn}` (only with `--demo-actors`, header `X-PCBD-User: org/user`, body JSON array of string args) → `{"result"}` or 400 `{"error": ErrorMessage}`. Without the flag → 404.
  - `GET /` → embedded UI.
- UI: one page, vanilla JS: tender table with status and flag badges; detail panel with seal root, bid list (or count before seal), flags with details; "Verify my bid" form (tender + commitment → proof → verify → green/red). No build step.

### Task 7.1: Handlers (test-first, fake ledger)

- [ ] Handlers depend on `type ledger interface { Evaluate(fn string, args ...string) ([]byte, error) }` so tests use a fake. Write `handlers_test.go` first: `TestListTendersSorted`, `TestBidsHiddenBeforeSeal` (fake `GetTender` status PUBLISHED, `ListBids` 3 items → body exactly `{"count":3}`), `TestBidsShownAfterSeal`, `TestVerifyReturnsIncluded`, `TestTxEndpointDisabledByDefault` (404), `TestUnknownTender404` (fake returns error containing `not found` → 404). Run → FAIL; implement; run → PASS.

### Task 7.2: Live API and UI

- [ ] Implement `main.go`/`index.go`, embed UI with `//go:embed ui`.
- [ ] **Verify**

Run: `./scripts/demo.sh >/dev/null && (cd app && go run ./cmd/pcbd-api --network ../network --as civil/public &) && sleep 5 && curl -s 127.0.0.1:8090/api/tenders | jq -r '.[] | "\(.tenderID) \(.status) \(.flagCount)"' && curl -s 127.0.0.1:8090/ | grep -o '<title>[^<]*'`
Expected:
```
DEMO-A CONTRACTED 2
DEMO-B CLOSED 2
<title>ProcureChain-BD public portal
```
- [ ] Visual check by `qa-engineer` with gstack `/browse` (tender table renders, flag badges visible, verify form returns green for B001's commitment).

**Done-criteria:** handler tests pass; curl output as above; QA screenshot shows tenders and flags.

**Risks/pitfalls:** Go 1.22+ `http.ServeMux` patterns (`GET /api/tenders/{id}`) are enough; no router dependency. `--demo-actors` holds private keys server-side: it is a demo convenience and must print a warning at start; production uses client-side signing (Gateway offline signing). The query functions are open to every channel member (README limitation), so the API's pre-seal hiding is a portal policy, not a ledger guarantee; say so in the UI footer.

**Effort:** 3–4 h.

**How to dispatch:** "Implement Phase 7 of docs/IMPLEMENTATION_PLAN.md. Scope: `app/cmd/pcbd-api/**`, `scripts/demo.sh`. TDD for handlers. No Node/npm; vanilla JS only. Done when handler tests pass and the curl check matches. Update TASKS.md." Then `qa-engineer` for the browser check.

---

## Phase 8: End-to-end scenario tests on the live network

**Goal:** Prove on the real network what the 37 unit tests prove on the fake stub, plus what only a real network can show: key-level endorsement enforcement, real certificate roles, and BFT fault tolerance (f = 2 of 7).

**Files:**
- Create: `app/e2e/{helpers_test.go,lifecycle_test.go,flags_test.go,security_test.go,bft_test.go,opening_test.go}` (all `//go:build e2e`), `scripts/e2e.sh`

**Interfaces:**
- Consumes: `fabric.Connect/Submit/SubmitWithOrgs/Evaluate/ErrorMessage` (Phase 4), `sealed.*`, `opening.*`, `ipfs.Kubo` (Phase 5).
- `helpers_test.go` provides: `const day = 5`; `func as(t *testing.T, user string) *fabric.Session` (cached per user); `func uniqueID(t *testing.T) string` (`E2E-<test name>-<unix nano>`, so tests never collide and can run in parallel); `func waitUntil(t *testing.T, unix int64)`; `func publish(t, id, method string, minBidders int) (closing, opening int64, estSalt string)` (estimate 1000000, closing = now + MinPeriod(method) + 2 day); `func bid(t, tender, bidderUser string, price int64) sealed.Secret`; `func security(t, tender, bidderID string, closing int64)`; `func mustFail(t, err error, substr string)`; `func flagCodes(t, tender string) []string`.
- `scripts/e2e.sh`: if the network is not up, run `network.sh down/up/channel/enroll --bench 1/deploy demo`; register bidders B001–B005 if not registered (ignore "already registered"); then `cd app && go test -tags e2e -count=1 -timeout 20m -v ./e2e/...`.

### Task 8.1: Life cycle and flags (each test `t.Parallel()`, own tender ID)

| Test | Scenario | Asserts |
|---|---|---|
| `TestLifecycleToPaid` | 3 bidders, security, close, 3 TOC approvals, reveals, evaluate, award, standstill, finalize, performance security, milestone (eng1 + monitor1), payment | final tender `CONTRACTED`, milestone `PAID`, seal `count == 3`, `VerifyInclusion` true for each commitment, no flags |
| `TestNoBidsFails` | close with 0 bids | status `FAILED`, flags `[NO_BIDS]` |
| `TestSingleBidFlags` | minBidders 3, 1 bid | flags ⊇ `SINGLE_BID`, `BELOW_MIN_BIDDERS`, status `CLOSED` |
| `TestLateAmendment` | RFQ published with closing = now + 9 day; `waitUntil(closing - 6 day)` so the amendment falls inside the 7-day window; amend with `newClosingAt = now + 6 day` → error `extension`; with `now + 8 day` → ok | flag `LATE_AMENDMENT`, version 2 |
| `TestCommitmentMismatchAndNotRevealed` | B1 reveals wrong price, B2 never reveals, wait `opening + 3 day + 1` then evaluate | B1 `INVALID` + `COMMITMENT_MISMATCH`, B2 `INVALID` + `NOT_REVEALED` |
| `TestDebarredExcluded` | B3 bids, registrar debars B3 until now+100 day before evaluation | flag `DEBARRED_EXCLUDED` subject B3, winner ≠ B3 |
| `TestNoResponsiveBid` | 2 bids, no security recorded | status `FAILED`, `NO_RESPONSIVE_BID` |
| `TestPriceFlags` | three tenders: winner 700000 (`ABNORMALLY_LOW`), winner 1150000 (`ABOVE_ESTIMATE`), prices 1000000/1004000/1009000 (`PRICE_CLUSTER`) | each flag present on its tender |
| `TestComplaintUpheldAndDismissed` | complaint during standstill blocks `FinalizeAward` (error); panel DISMISSED → `AWARD_PROPOSED`; second tender UPHELD → `OPENED`, winner cleared | statuses and errors as in README R11–R13 |
| `TestAwardLapsed` | award, wait `28 day + 1`, `RecordPerformanceSecurity` → error; `FlagAwardLapsed` | flag `AWARD_LAPSED` |
| `TestLatePayment` | milestone approved, wait `30 day + 1`, `RecordPayment` | `PAID` + `LATE_PAYMENT` |

- [ ] Write the tests and helpers, run `./scripts/e2e.sh -run 'Lifecycle|Flags|Bids|Amend|Mismatch|Debar|Responsive|Price|Complaint|Lapsed|Payment'` → all PASS. Wall time target ≤ 6 min thanks to `t.Parallel()` (the longest waits are about 150 s).

### Task 8.2: Security on the real network

| Test | Asserts |
|---|---|
| `TestWrongRolesRejected` | bidder → `PublishTender` error contains `role`; `lged/pe1` → `RegisterBidder` error `role`; `bppa/registrar1` impersonating bank → `RecordBidSecurity` error `role`; a `TEC_CHAIR` of another MSP is not available, so assert `cag/toc-cag` → `FinalizeEvaluation` error `role` |
| `TestDeadlineEdges` | bid at `closing - 1 day` accepted; `CloseTender` before closing → error; after `waitUntil(closing+1)` a new `SubmitBid` → error contains `closed` (Review Focus 3) |
| `TestKeyLevelPolicyEnforced` | `SubmitWithOrgs([BPPAMSP, BCCMSP], "AmendTender", ...)` → commit status `ENDORSEMENT_POLICY_FAILURE` (assert via `ErrorMessage` or `client.CommitError.Code`); same call with `[LGEDMSP, BPPAMSP]` → ok |
| `TestDefaultPolicyEnforced` | `SubmitWithOrgs([BPPAMSP], "SubmitBid", ...)` → `ENDORSEMENT_POLICY_FAILURE` (BCC missing) |
| `TestUnregisteredBidderRejected` | `bppa/bench0` (cert with `bidderId=B100` from `enroll.sh --bench 1`, never passed to `RegisterBidder` by e2e.sh) → `SubmitBid` error contains `not registered` |

- [ ] Write, run `./scripts/e2e.sh -run 'Roles|Deadline|Policy|Unregistered'` → PASS.

### Task 8.3: Threshold opening end to end

- [ ] `TestThresholdOpeningE2E`: keygen, sealed packages in IPFS, partial before `OPENED` refused, after 3 approvals: 2 partials → `Combine` error; 3 partials from 3 orgs → decrypt, commitment equals on-chain, TOC `RevealBid` → `REVEALED`. Also `TestTamperedPackageDetected`: re-adding modified bytes yields a different CID than on chain (content addressing). Run → PASS.

### Task 8.4: BFT fault tolerance (not parallel; runs last)

- [ ] `TestBFTToleratesTwoFaultyOrderers`: `docker stop` orderers 6 and 7 → `RegisterBidder` (new ID) commits within 30 s. Stop orderer 5 as well (3 down, quorum 5 of 7 lost) → a submit does **not** commit within 30 s (context deadline). `docker start` all three → a new submit commits within 90 s and all peers report the same height (`peer channel getinfo` via `exec.Command`, or `qscc GetChainInfo` through `Evaluate` on each peer). `t.Cleanup` always restarts the orderers.
- [ ] Run `./scripts/e2e.sh -run BFT -v` → PASS; paste timings into `perf/results/bft-fault.md` (used by Phase 10).

**Done-criteria:** `./scripts/e2e.sh` (all tests) → `PASS`, `ok pcbd/e2e`; every flag code in README appears in at least one test's assertions (check: `grep -ohE 'LATE_AMENDMENT|NO_BIDS|SINGLE_BID|BELOW_MIN_BIDDERS|COMMITMENT_MISMATCH|NOT_REVEALED|DEBARRED_EXCLUDED|NO_RESPONSIVE_BID|ABNORMALLY_LOW|ABOVE_ESTIMATE|PRICE_CLUSTER|AWARD_LAPSED|LATE_PAYMENT' app/e2e/*.go | sort -u | wc -l` → `13`).

**Risks/pitfalls:** Parallel tests submitting as the same bidder to different tenders is fine (different BID keys); two tests writing the same BIDDER key (debarment) are not, so `TestDebarredExcluded` uses its own bench bidder. MVCC conflicts show up as `MVCC_READ_CONFLICT`; the helper should retry a submit once on that code. BFT test: stopping the current leader triggers a view change that can take tens of seconds; use generous timeouts. Gateway commit-status calls go to the gateway peer, not orderers, so they still work while orderers are down.

**Effort:** 4–6 h.

**How to dispatch:** to `qa-engineer` or `coder`: "Implement Phase 8 of docs/IMPLEMENTATION_PLAN.md. Scope: `app/e2e/**`, `scripts/e2e.sh`, `network/scripts/enroll.sh` (only if `--bench` is missing). Do not change chaincode or app/internal; if a test reveals a bug, stop and report it (it goes to `debugger`). Done when `./scripts/e2e.sh` passes and the flag grep prints 13. Update TASKS.md."

---

## Phase 9: Performance measurements

**Goal:** Real numbers for report §6 ("load is modest"): throughput and latency of `SubmitBid` and of queries on the 7-orderer BFT network on this laptop, plus the BFT fault timings from Task 8.4.

**Files:**
- Create: `app/cmd/pcbd-bench/{main.go,stats.go,stats_test.go}`, `perf/README.md`, `perf/results/` (outputs)
- Optional: `perf/caliper/` (only if Node was installed in Phase 0)

**Interfaces:**
- `pcbd-bench --network ../network --tender T --bidders bppa/bench0..bppa/bench19 --duration 60s --mode submit|query --out ../perf/results/<name>.csv`. Each worker is one bidder looping `SubmitBid` (replacing its own bid, so no MVCC conflicts between workers) or `GetTender`; records start, end, status per tx.
- `stats.go`: `func Summarize(lat []time.Duration, failures int, elapsed time.Duration) Summary` with `TPS, P50, P95, P99, Max, Failures`.

### Task 9.1: Bench tool

- [ ] Tests first: `TestSummarizePercentiles` (latencies 1..100 ms → P50 50 ms, P95 95 ms, P99 99 ms), `TestSummarizeTPS` (100 ok in 10 s → 10.0). Implement; `go test ./cmd/pcbd-bench/...` → PASS.
- [ ] Enroll and register 20 bench bidders: `./network/network.sh enroll --bench 20` then a loop of `pcbd invoke RegisterBidder B1xx ...`. Publish an OTM tender with closing = now + 28 day + 600 s (demo build: ~12.5 min, enough for all runs).

### Task 9.2: Runs and report table

- [ ] Run, three times each: submit with 1, 5, 20 workers; query with 20 workers. Write `perf/results/summary.md` with a table: workers, TPS, p50, p95, p99, failures; plus machine spec (CPU, RAM, Fabric version, BatchTimeout 1s, 7 BFT orderers, 1 peer per org) and the Task 8.4 fault timings.
- [ ] **Verify**

Run: `cat perf/results/summary.md | grep -cE '^\| (1|5|20) '`
Expected: `≥ 4` rows; failures column 0 for submit runs (or explained).

- [ ] (Optional) Caliper: `npx caliper bind --caliper-bind-sut fabric:fabric-gateway` and a workload module for `SubmitBid`; only if Node exists. The Go tool is the default because it needs no new toolchain.

**Done-criteria:** stats tests pass; summary table exists with numbers.

**Risks/pitfalls:** Numbers on one laptop are not production numbers; say so in the report. BatchTimeout dominates latency at low load (expect ~1–2 s p50). Do not run the bench while e2e tests run.

**Effort:** 2–3 h.

**How to dispatch:** "Implement Phase 9 of docs/IMPLEMENTATION_PLAN.md. Scope: `app/cmd/pcbd-bench/**`, `perf/**`. TDD for stats. Done when `perf/results/summary.md` has the table. Update TASKS.md."

---

## Phase 10: Documentation, final demo script and report updates

**Goal:** Every document tells the truth about what is now built. Run this after the last phase you complete (even after Phase 4 only).

**Files:**
- Create: `README.md` (repo root): what it is, prerequisites (Phase 0 list), `./scripts/demo.sh`, `./scripts/e2e.sh`, layout, scale-downs (copy the table above), remaining limitations.
- Modify: `chaincode/README.md` — "Build and test" gets a "Deploy" subsection (`network.sh up/channel/enroll/deploy demo`); "Limitations": remove "Not deployed to a live Fabric network ... key-level endorsement policy ... not enforced by a real peer"; keep the rest; add "the demo build (`-tags demotime`) uses 1 day = 5 s".
- Modify: `report/sections/08-contract.md` (Implementation paragraph: deployed on a 7-orderer SmartBFT Fabric v3 network on one machine; e2e results; replace "has not been deployed"), `report/sections/05-network.md` (one sentence on the laptop scale-down, pointing to README), `report/sections/06-consensus.md` (one short table or sentence with measured TPS/latency and the f=2 fault test, only if Phases 8–9 ran). Rebuild: `cd report && ~/.venvs/procurechain/bin/python build_docx.py` and `report/build/preview.sh`.
- Modify: `TASKS.md` (System status section rewritten; Done/Next/Open questions).

- [ ] **Verify**

Run: `grep -rniE 'not deployed|has not been deployed|Docker is unavailable' report/sections chaincode/README.md TASKS.md`
Expected: no output (or only statements about parts still not built, worded explicitly).

Run: `report/build/preview.sh 2>&1 | tail -1`
Expected: page count ≤ 15 (the assignment limit noted in TASKS.md).

**Risks:** The 15-page budget: add at most ~6 lines to the report in total; put details in README. Do not overstate: say "single-host deployment", list scale-downs.

**Effort:** 1–2 h.

**How to dispatch:** `docs-writer` (haiku) for `README.md` and `chaincode/README.md`; report section edits are prose for the submitted report, so the main session or `docs-writer` with the explicit ≤6-line budget, then rebuild and check pages. Scope: `README.md`, `chaincode/README.md`, `report/sections/05-network.md`, `06-consensus.md`, `08-contract.md`, `TASKS.md`.

---

## Phase 11: Optional design hardening (pick any; each is independent)

Each item: dispatch to `coder` with "Implement Task 11.x of docs/IMPLEMENTATION_PLAN.md; TDD; chaincode tests must stay ≥83%; redeploy with sequence+1 (`network.sh deploy` must accept `SEQUENCE=2`)". Chaincode upgrades need approvals satisfying LifecycleEndorsement (BPPA, CAG, ACC + majority), which the deploy script already collects.

- **11.1 Complaint key-level policy (report §5.4, BPPA AND CAG).** In `FileComplaint`, set the COMPLAINT key's validation parameter with `statebased.NewStateEP` + `AddOrgs(RoleTypePeer, MSPBPPA, "CAGMSP")` (add `MSPCAG = "CAGMSP"` to `model.go`). Test `TestComplaintKeyPolicy` modelled on `TestPublishValidationAndEndorsementPolicy` (fake `valParams` contains both MSPs for the complaint key). E2E: `ResolveComplaint` endorsed without CAG → `ENDORSEMENT_POLICY_FAILURE`. ~1.5 h.
- **11.2 Stricter award policy (report §5.4 AWARD row).** At `ApproveAward`, replace the TENDER key policy with PE AND BPPA AND CAG. Exact "(CAG OR ACC)" needs a signature-policy envelope built outside `statebased` (which only ANDs orgs); see Open question 3. ~1.5 h.
- **11.3 Endorsement-time clock-skew check (report §8.2 Time oracle, ±30 s).** Package var `maxSkewSeconds int64` (0 = off, the unit-test default); `main` sets it from env `PCBD_MAX_SKEW_SECONDS` in the CCaaS container (30). `now(ctx)` returns error `timestamp skew` when `|txTime - time.Now().Unix()| > maxSkewSeconds`. This runs only at endorsement in Fabric (validation does not re-execute chaincode), which is exactly the report's design; document it as the single exception to "no time.Now()". Tests: `TestSkewCheckOffByDefault`, `TestSkewCheckRejectsOldTimestamp` (set var, fake ts = now-31). ~1.5 h.
- **11.4 Private 3-node IPFS swarm** (report §5.1, replication 3): three Kubo containers with a shared `swarm.key`, `LIBP2P_FORCE_PNET=1`, bootstrap list = each other; `ipfs.Kubo.Add` pins on all three. Verify: stop node 1, `cat` from node 2 works. ~2 h.
- **11.5 Pedersen DKG** replacing the dealer in `opening.Generate` using `go.dedis.ch/kyber/v4/share/dkg/pedersen` (5 in-process participants in the demo; `public.json`/share formats unchanged so Phase 5 code is untouched). Test: `TestDKGSharesDecrypt` reuses `TestAnyThreeOfFiveRecoverS`. ~3 h.
- **11.6 Daily public anchoring (report §7.4 item 3):** `pcbd anchor --from-block a --to-block b` fetches blocks via `qscc GetBlockByNumber`, Merkle root over SHA-256 of each block's header bytes, writes `anchors/<date>.txt`; `ots stamp` (python `opentimestamps-client` in `~/.venvs/procurechain`, needs internet). ~2 h.
- **11.7 OCDS export:** `GET /api/ocds/{id}` mapping tender/award fields to an OCDS release. ~2 h.

**Deferred, not planned (remain README limitations):** pseudonymous bid keys `H(bidderID‖salt)` with a BPPA/BCC private data collection (report §7.3) and the KYC private data collection — both change key layouts across most functions and need collection configs; separate AWARD key; JWS verification inside chaincode; 2 peers per org and a DR site; HSM/smart-card keys.

---

## One-command demo (final form)

`./scripts/demo.sh` (after Phase 4, extended by Phases 5–7):
1. checks prerequisites; 2. `network.sh down` then `up`, `channel`, `enroll`, `deploy demo` (and IPFS from Phase 5); 3. starts oracle simulators (Phase 6); 4. runs DEMO-A (full life cycle to milestone payment, threshold opening, COI check) and DEMO-B (single bid); 5. prints the summary table with statuses, winners and flags; 6. starts the public portal at http://127.0.0.1:8090 (Phase 7; `--no-api` to skip). Flags: `--keep` leaves the network running (default), `--down` tears it down at the end.

---

## Self-review notes (spec coverage)

- Report §3: consortium, BFT, Fabric v3, on/off-chain split → Phases 1, 3, 5. §4: SHA-256 commitments (4.1), ECDSA identities via CA (2), key management scaled down (table), threshold opening 3-of-5 with TOC+BPPA+CAG holders (5). §5: node types (1, 2, 5, 6), topology, protocols (gRPC/TLS by Fabric, libp2p by Kubo, HTTPS REST oracles/portal by 6–7), validator selection and channel policies (configtx in 1), endorsement policies (3, 8, 11.1–11.2). §6: SmartBFT n=7 f=2 (1, 8.4), measured load (9). §7: block/tx structure is Fabric's own; world-state keys unchanged; CouchDB (1); Merkle seal and inclusion proofs (4, 7, 8); doc Merkle tree and daily anchoring (MVP uses single-file docHash; anchoring 11.6). §8: R0–R17 and all 13 flags (8.1–8.2), oracles (6), failure modes exercised: late bid, leakage (5), refusal to reveal (8.1), oracle replay (6), BFT collusion bound (8.4), MVCC retry (8), IPFS tamper (8.3).
- Known gaps by design: pseudonymous bid keys, KYC private data, separate AWARD key, registry/schedule-of-rates oracles (registrar enters `regNoHash` directly), Merkle tree over tender document files (single-file `docHash` instead). All listed under Deferred or Phase 11.

---

## Open questions for the user

1. **Deadline.** The report is due today and the MVP (Phases 0–4) is roughly 15–20 hours of work. Do you want to submit the report as is (it truthfully says "not deployed") and build the system afterwards, or delay/annotate the submission? If built after submission, Phase 10's report edits apply only to a later version.
2. **Docker access.** Approve and run `sudo usermod -aG docker bot13` (then re-login). Agents cannot do this.
3. **Award endorsement policy (Task 11.2).** Accept "PE AND BPPA AND CAG" as the enforceable approximation of the report's "PE AND BPPA AND (CAG OR ACC)", or import Fabric's policy DSL to build the exact OR (larger dependency)? Or leave it deferred?
4. **Demo time scale.** 1 day = 5 s makes the demo ~5 min and the full e2e suite ~6 min. OK, or prefer 1 day = 2 s (faster, more timing flakiness)?
5. **Fabric version pin.** Use the newest 3.x release `install-fabric.sh` offers (3.1.1 assumed). Any course requirement for a specific Fabric version?
6. **Node / Caliper.** Is a Caliper report required by the course, or is the Go load generator acceptable? Caliper means installing Node 20.
7. **Commits.** Should each phase be committed on its own branch `impl/phase-N` and opened as a PR to the private repo, or kept uncommitted until you review?
