# TASKS — Topic 15: Public Procurement Transparency (ProcureChain-BD)

Deadline: 5 Nov 2026 · Submit to kazi@cse.ku.ac.bd (subject: "MSc <student id>, <title>")
Plan: ~/.claude/plans/home-bot13-downloads-assignment-pdf-i-n-encapsulated-eclipse.md

## System status: MVP runs live (branch impl/live-mvp, 2026-11-08)
Phases 1–4 of docs/IMPLEMENTATION_PLAN.md are merged into main (PRs #3 network, #1 chaincode, #2 client; 2026-11-08). First live run done on Docker + Fabric 3.1.5: `network.sh up/channel/enroll/deploy demo/smoke` and `scripts/demo.sh` (run twice back to back) all pass; network left DOWN. Live bugs fixed: healthchecks (images have no wget/nc), `BlockValidation` type (ImplicitMeta ANY Writers; configtxgen 3.1.5 rejects ImplicitOrderer), CA bootstrap `maxenrollments: 1`, discovery wait 30x2 s, GetTender return schema (`Cycle` needed `metadata:"-"`, unit test added). Civil must approve the definition too (a peer only runs chaincode its org approved). Gateway discovery handled the award key-level policy: no `--endorsers` fallback needed.
- network/: Fabric 3.1.5, 7 SmartBFT orderers, 6 peers (CouchDB on BPPA), 8 Fabric CA 1.5.22 servers, TLS everywhere, generated secrets gitignored; `python3 network/tests/static_check.py` → 185 passed.
- chaincode/: CCaaS mode with mutual TLS, `-tags demotime` (1 day = 5 s; production 86400), Dockerfile; AWARD key with PE AND BPPA AND (CAG OR ACC), complaints BPPA AND CAG (no PE veto), bidders only from BPPAMSP, TOC members only from tender PE/BPPA/CAG; 84.6% coverage, tests pass with and without demotime.
- app/ + scripts/demo.sh: pcbd CLI (fabric-gateway, mandatory TLS, secrets never in argv, `--endorsers` fallback), demo asserts every expected outcome; 80–85% coverage.
- Phase 3 deploy/smoke built (`network/scripts/deploy-cc.sh`, `smoke.sh`, `compose/compose-cc.yaml`); Phases 6–10 not merged/built. Phase 5 is built offline on branch impl/phase-5-sealed-bids (PR open, not merged).

## Done
- Tooling: Python venv ~/.venvs/procurechain (python-docx, pypandoc_binary/pandoc 3.9); Go 1.27.3 at ~/.local/go
- Research + verified citations: report/research-notes.md (PPR 2025 now in force; CPI 2025 = 24, rank 150; TIB 2025 top-5% = 61.31%)
- 8 diagrams rendered (fig3 sealed-bid dropped from the report for page budget; source kept)
- Report sections 1–9 + references; build: `cd report && ~/.venvs/procurechain/bin/python build_docx.py`; page preview: `report/build/preview.sh` (15 pages)
- Peer review, code review, prose scan of the report (see git history)
- Private GitHub repo: https://github.com/mahi-chan/assignment
- docs/IMPLEMENTATION_PLAN.md (Phases 0–11)
- Phases 1–4 code merged after code + security review rounds (PRs #1–#3)

## Decisions (2026-11-05, enterprise defaults)
- Fabric 3.1.5, Fabric CA 1.5.22; all images pinned to exact tags
- Award key-level policy exactly as report (separate AWARD key); complaint policy BPPA AND CAG
- Channel Admins and LifecycleEndorsement: BPPA+CAG+ACC plus a majority of all orgs (5 of 8); lifecycle needs BPPA, CAG, ACC, BCC, LGED; chaincode definition uses its own --signature-policy BPPA AND BCC
- Production build uses real days; 1 day = 5 s only under `-tags demotime`
- TLS everywhere incl. CAs; CA registrars limited to client identities with role,bidderId; generated secrets gitignored; host ports on 127.0.0.1
- Go load generator for Phase 9 (no Node/Caliper)
- Branch + PR per phase, code-reviewer + security-reviewer before merge; merging needs the user's OK

## In progress
- CI (Go template, 6 required stages) first run on main failed: staticcheck SA4006 (test never compared the printed key hash — fixed into a real assertion), gosec G115 (smallScalar now bounds-checked) and 8× G304 (operator-chosen paths; each `#nosec G304` carries its reason), integration step crashed on a template bug (f-string escape in the secret loader; fixed in ~/dotclaude templates go/node/python and the project copy). gitleaks passed: no secret was committed (ci-fix's secret_leak label was a misclassification). Branch fix/ci-go-findings, shipped as a PR.
- LIVE RUN WORKS (2026-11-08): Docker usable via the docker group; Fabric 3.1.5 + CA 1.5.22 binaries from official release tarballs in ~/fabric/fabric-samples; images pulled. PR #6 (impl/live-mvp, head dd93e93): network up/channel/enroll verified live, Phase 3 deploy + smoke implemented (19/19 PASS incl. real-peer SBE enforcement and AWARD needing CAG/ACC), demo.sh DEMO COMPLETE twice on fresh networks. Security review APPROVE (BlockValidation ANY Writers is correct for BFT: peers verify 5-of-7 consenter signatures); code review APPROVE with fixes, all applied and re-run live. Awaiting the user's OK to merge.
- Phase 5 MERGED (PR #4, 2026-11-08) after code + security reviews: 4-of-5 opening (no org may hold ≥ t shares), BPPA dealer, opening key anchored on chain via RegisterOpeningKey (BPPA REGISTRAR, write-once, key policy BPPA AND CAG; SubmitBid needs a registered key), docHash + registered-hash checks in bid seal/opening reveal, padded packages. Live checks still pending.
- Phase 6 (oracle simulators + conflict-of-interest check), built offline on branch impl/phase-6-oracles (PR open, not merged).
  - Review status (PR #5): code review approve-with-changes and security review findings fixed (mutual TLS on oracles, `pcbd verify-attestation`, signed IBAS advice, IBAS retries); security re-review clean except an accidentally committed 20 MB oracle binary, now being removed with small hardening (serial reuse, dead-letter for poison events, docs). Merge needs the user's OK.
  - Code + tests done: `app/internal/jws` (ES256 compact JWS, stdlib only, raw 64-byte r||s, pinned key and kid, header allow-list rejects none/HS*/crit/jwk, iat/exp max 600 s, jti replay cache until exp; 92% coverage), `app/cmd/pcbd-oracle` (`bank` on 127.0.0.1:8091: POST /guarantees -> RecordBidSecurity, POST /performance-securities -> RecordPerformanceSecurity with `--perf-endorsers lged,bppa,cag` because R14 writes the AWARD key; `ibas` on 127.0.0.1:8092: follows PaymentRequested, checks GetMilestone is APPROVED before RecordPayment, resubscribes from the last block; HTTPS with a per-run self-signed certificate (key in memory only), request size and time limits, graceful shutdown; signing key 0600 in a 0700 `.pcbd-oracle/`; 87% coverage), `pcbd coi` (pure `conflicts()` + command, exit 1 on CONFLICT) with `scripts/data/{coi-relations,committee-DEMO-A}.json`; demo.sh now uses the oracles and asserts the new outputs; static_check 214 pass.
  - Review fixes (PR #5): mutual TLS on both oracles (`--client-ca` and `--allow-client` required, others 403; demo makes a per-run client CA and certificate); `pcbd verify-attestation --kind guarantee|performance|payment` audits a stored JWS (pinned key and kid, claims equal the ledger, `serial.sha256(jws)` equals securityRef / performanceSecurityRef / paymentRef; expiry ignored for audits); the bank keeps every JWS in `.pcbd-oracle/attestations/` (0600), IBAS signs its payment advice with its own ES256 key (`ibas-es256.key.pem`) and the paymentRef is `IBAS-<tender>-<n>.<sha256(jws)>`; IBAS retries transient failures (5 attempts, 0.5 s doubling) and restarts the stream at the failed block; bank reads the ledger before issuing (409 with the existing ref), a log failure is a 500, an ambiguous submit is resolved by re-reading the ledger; IDs follow the chaincode validID rule; jws rejects duplicate header members and consumes the jti last.
  - On-chain references are hashes: guaranteeRef = `BG-<n>.<sha256 of the JWS>`, performance ref `PS-<n>.<sha256>`, paymentRef = `IBAS-<tender>-<n>.<sha256 of the payment advice>`; the JWS and advice stay off chain.
  - PENDING LIVE VERIFICATION (no Docker/Fabric here): demo lines `bank oracle: BG-<n> bid security for B00x VALID` (x3), `bank oracle: PS-<n> performance security ... VALID`, `ibas: paid DEMO-A milestone 1 ref IBAS-DEMO-A-1.<hash>`, `CONFLICT lged/tec1 spouse-owner B003`; whether R14 via the oracle passes with `--perf-endorsers lged,bppa,cag` (or discovery alone); mutual TLS handshake of curl with the self-signed server certificate and the openssl-made client certificate, the verify-attestation lines (3 guarantees, tampered copy, performance, payment); two consecutive demo runs.
  - Known limits: the chaincode does not verify the JWS (README limitation stays); a poison event that always fails (a chaincode rejection other than "APPROVED required") makes IBAS restart the stream at that block every 2 s until fixed; IBAS replays events from block 0 by default (safe because it checks the ledger status first; `--start-block` skips old ones); the oracle JWS key is its own file, not the Fabric enrolment key.
  - Code + tests done: `app/internal/opening` (Ed25519 Shamir 4-of-5 with a no-org-holds-threshold rule, partial decryptions, `filippo.io/edwards25519` v1.2.0), `app/internal/sealed/pkg.go` (ElGamal KEM + AES-256-GCM, AAD tenderID|bidderID), `app/internal/ipfs` (Kubo RPC client), CLI `opening keygen|partial|reveal`, `tender doc`, `bid seal|submit`; `network/compose/compose-ipfs.yaml` wired into `network.sh up/down`; static_check 208 pass; demo.sh wired (DEMO-A: encrypted bids, TOC reveal of B004, B005 wrong reveal; assertions that decrypted prices equal revealed prices).
  - PENDING LIVE VERIFICATION (no Docker/Fabric here): Task 5.3 Step 3 (Kubo container start, add/cat round trip, healthcheck, entrypoint override), Task 5.4 Step 3 (demo grep for `opening partial before OPENED`, `TOC revealed B004 price=900000`, DEMO-A `winner=B003`, flags `ABNORMALLY_LOW B003 | COMMITMENT_MISMATCH B005`), two consecutive demo runs.
  - Known limits (documented in code): dealer split (dealer sees the key while `opening keygen` runs; DKG is Task 11.5); partials carry no proof of correct decryption (a wrong partial yields `package authentication failed`, never garbage, but the faulty holder is not named); share files are plaintext 0600 on disk (real holders would keep them on a token); the OPENED check in the CLI is a convenience, the on-chain approvals are the audit trail.

- CI full pipeline, project side (branch ci/full-pipeline, stacked on PR #6; 2026-11-08): `.ci/config` (COVERAGE_MIN=84, EXTRA_BUILD_TAGS=demotime, INTEGRATION_TIMEOUT_MIN=45), `.ci/lint.sh` (static_check.py + Fabric 3.1.5 configtxgen genesis-block validation, sha256-pinned), `.ci/integration-setup|teardown|collect-logs.sh`, `app/e2e` (`-tags integration`: up, channel, enroll, deploy demo, smoke 19 PASS, demo.sh; ~6.5 min locally). Shellcheck warnings fixed in network/env.sh and channel.sh, golang.org/x/net bumped to 0.62.0 (trivy HIGH CVE-2026-78661), CI memory profile `network/ci-profile.env` (used when CI=true or PCBD_PROFILE=ci). `.github/workflows/ci.yml` is synced from the template by the main session, not edited here.
- CI fault test, fuzzing and load check (branch ci/fault-fuzz-load, 2026-11-09): `app/e2e` now also runs, on the network the demo leaves up, (1) a BFT fault test (stop 2 of 7 orderers: a tender publish commits; stop a 3rd: the submit fails fast and nothing commits; restart all: a publish commits again and all 7 orderers reach the same height, via osnadmin) and (2) a load check (200 PublishTender txs, 8 workers, 500 GetTender queries; bounds: 0 failures, commit p95 < 15 s, >= 2 tx/s, query p95 < 5 s; summary line in the log and `.ci/artifacts/perf/results/ci-load.txt`). Go fuzz targets (14) in `app/internal/opening`, `app/internal/sealed` and `chaincode` (merkle/VerifyInclusion/validID); `.ci/config` FUZZ_TIME=20s drives the new generic fuzz step of the Go CI template (stage 2). Fuzzing found one bug: `Encrypt` accepted a non-UTF-8 bidder ID that JSON then rewrote, so the package could not be decrypted (fixed in `sealed.aad`, crasher kept in `testdata/fuzz`). The task named `app/internal/jws`: that package does not exist on main, so nothing was fuzzed there. Measured: fault test 27 s; load 68 tx/s, commit p95 144 ms locally and 20 tx/s, p95 545 ms on the GitHub runner; whole e2e 6.8 min locally, 8.5 min in CI; fuzz step 14 targets x 20 s = about 5.5 min in stage 2. `PCBD_E2E_REUSE=1` (dev only) runs just the two new checks against an already deployed network.

## Next
- Merge PR #6, then run the live demo with PR #5 (oracles) and merge it if it passes
- Phases 7–10 (dashboard, more e2e tests, full Phase 9 bench (CI has only the short load check), docs + report fixes); review the PR for the CI fault/fuzz/load checks
- You: report submission (name / student ID / teacher name, check .docx ≤15 pages, zip chaincode/, send email)

## Open questions
- CI template staged on main at 18:43 (CLAUDE.md, .github/workflows/ci.yml, .env.ci.example, .gitignore, .claude/test-cmd) is the Python template; this project is Go. `.claude/test-cmd` runs `pytest -q tests/unit`, which doesn't exist here, so the stop hook's test step fails. Needs a Go version (`cd chaincode && go test -buildvcs=false ./... && cd ../app && go test ./...`) — user's call.
- Opening-key trust anchor (PR #4 security re-review): `RegisterOpeningKey`/`GetOpeningKey` added to the chaincode (BPPA registrar, write-once, key policy BPPA AND CAG, `SubmitBid` needs it). `AmendTender` can no longer change the opening key; the registered hash is the trust anchor. Needs the live deploy to take effect, and the plan/report should mention rule R1b (Phase 10).
- Phase 10 report fix (do not edit report/ in a phase PR): report/sections/04-crypto.md lines 33 and 39 must say 4-of-5 ("any four can decrypt and three cannot; the PE's three shares fall short"). Decision: threshold 4-of-5 because with 3-of-5 the PE's three TOC members could open every bid alone (security review of PR #4); also docs/IMPLEMENTATION_PLAN.md Phase 5 and Global Constraints say 3-of-5.
- Known limit (accepted, PR #4 review): no proof that a bid package encrypts the committed bid, so a bidder can upload a garbage package and get a last look before deciding to reveal. Mitigation: bid-security forfeiture for unrevealed bids; future work: verifiable encryption / NIZK. No chaincode change in Phase 5.
- Dealer split: keygen must run on a neutral organisation's machine and its copies be shredded (network/README.md); DKG is Task 11.5.
- (Answered, live run) Award-stage txs do not need `--endorsers`: gateway discovery picks up the key-level policies.
- Phase 10 doc fixes: docs/IMPLEMENTATION_PLAN.md lines 64, 136–137, 366, 385 (policies now 5 of 8, CA TLS on, no `-b admin:adminpw`); report §5.4 R14 row ("BPPA AND BCC") and "award fields kept inside the tender record" are out of date (R14 now needs the AWARD policy)
- Name, student ID, course code/title for cover and email subject
- Teacher's full name for "Submitted to"
- Confirm "Computer Science and Engineering Discipline, Khulna University" wording
- Course AI-use policy (add a disclosure line if required)
- PPR 2025 day-counts (tender period, standstill, performance security) not verified; report marks them as configurable/illustrative

## Rubric checklist
| Criterion | Where | Evidence |
|---|---|---|
| Problem 10% | §1 | BPPA/TIB/CPI facts, 6 limitations, why blockchain |
| Requirements 10% | §2 | FR-1..FR-20 table with rule tags + NFR line |
| Design 15% | §3 | 3 comparison tables, Fig 1 architecture, Fig 2 data flow |
| Crypto 10% | §4 | SHA-256 uses, ECDSA P-256, key table, threshold opening |
| Network 10% | §5 | node table, Fig 3 topology, protocols, endorsement policies |
| Consensus 10% | §6 | why BFT, 10-step flow, Fig 4, fault-tolerance table |
| Data structure 10% | §7 | header/tx tables, world-state schema, Merkle uses, Fig 5 |
| Smart contract 25% | §8 | Fig 6 state machine, R0–R17 rule table, oracle table, failure modes, Fig 7, code |
