# TASKS — Topic 15: Public Procurement Transparency (ProcureChain-BD)

Deadline: 5 Nov 2026 · Submit to kazi@cse.ku.ac.bd (subject: "MSc <student id>, <title>")
Plan: ~/.claude/plans/home-bot13-downloads-assignment-pdf-i-n-encapsulated-eclipse.md

## System status (2026-11-09)
Phases 1–6 built; main runs live in CI on every push: full network up (7 SmartBFT orderers, 6 peers, 8 CAs), chaincode deploy + smoke, demo.sh end to end, e2e incl. BFT fault (2 orderers down) and load check, fuzzing, gosec/govulncheck/gitleaks/trivy. Security audit (2026-11-09, /cso + health review) → hardening batches, plan ~/.claude/plans/procurechain-hardening.md (decisions D1 3-of-5 opening over PE/BPPA/CAG/ACC/BCC, D2 bid privacy before opening, D3 per-org keys).

## Done
- Tooling: Python venv ~/.venvs/procurechain (python-docx, pypandoc_binary/pandoc 3.9); Go 1.27.3 at ~/.local/go
- Research + verified citations: report/research-notes.md (PPR 2025 now in force; CPI 2025 = 24, rank 150; TIB 2025 top-5% = 61.31%)
- 8 diagrams rendered (fig3 sealed-bid dropped from the report for page budget; source kept)
- Report sections 1–9 + references; build: `cd report && ~/.venvs/procurechain/bin/python build_docx.py`; page preview: `report/build/preview.sh` (15 pages)
- Peer review, code review, prose scan of the report (see git history)
- Private GitHub repo: https://github.com/mahi-chan/assignment
- docs/IMPLEMENTATION_PLAN.md (Phases 0–11)
- Phases 1–4 code merged after code + security review rounds (PRs #1–#3)
- Merged hardening: B1 chaincode (PR #10), B3 network/ops (PR #11), CI download retries (PR #13); CI fault/fuzz/load (PR #9)

## Decisions (2026-11-05, enterprise defaults)
- Fabric 3.1.5, Fabric CA 1.5.22; all images pinned to exact tags
- Award key-level policy exactly as report (separate AWARD key); complaint policy BPPA AND CAG
- Channel Admins and LifecycleEndorsement: BPPA+CAG+ACC plus a majority of all orgs (5 of 8); lifecycle needs BPPA, CAG, ACC, BCC, LGED; chaincode definition uses its own --signature-policy BPPA AND BCC
- Production build uses real days; 1 day = 5 s only under `-tags demotime`
- TLS everywhere incl. CAs; CA registrars limited to client identities with role,bidderId; generated secrets gitignored; host ports on 127.0.0.1
- Go load generator for Phase 9 (no Node/Caliper)
- Branch + PR per phase, code-reviewer + security-reviewer before merge; merging needs the user's OK

## In progress
- PR impl/portal-g1 (2026-11-10): client portal group G1 "Foundation" (Tasks 1-6: showcasetime chaincode build, SubmitTx, state dir/roster/argon2id accounts, sessions/login/CSRF, GOV.UK-style layout + a11y test, custodial pool, /healthz); fast tests green, live check (plan Task 6 step 5, Docker target and `deploy showcase` smoke) not run; CI pending.
- PR impl/portal-g2 (2026-11-10): client portal group G2 "Journey screens" (Tasks 7-13: internal/procure shared with the CLI, task inbox + tender + audit pages, action framework, PE/registrar/bidder/bank/committee actions, simulated competitors, System page); fast tests green, app coverage 87.1%; live walk-through (plan Task 13 step 6) and FinalizeEvaluation/ApproveAward endorser discovery not run; CI pending. Stacked on PR g1.
- PR impl/portal-g3 (2026-11-10): client portal group G3 "Live journey" (Tasks 14-15: app/e2e/portal_helpers_test.go harness with mTLS oracles + cookie-jar browser, app/e2e/portal_test.go whole tender through HTTP as 14 separate accounts, wired into TestLiveNetworkAndDemo before the fault test); compile-checked (vet -tags integration,demotime) and fast tests green, never run live; expected 6-8 min of the 60 min CI budget (T closes ~150 s after publish, so the bid steps must finish within it); the plan's 4 tx IDs on the third share became 3 (only simulated B003-B005 auto-reveal). `PCBD_E2E_PORTAL_SMOKE=1 go test -tags integration -run TestPortalSmoke ./e2e/` checks login on a dev network. Stacked on PR g2.
- PR impl/portal-g4 (2026-11-12): client portal group G4 "CD" (Tasks 17-18: dotclaude CD template copy, `.cd/config`, portal/oracle Dockerfiles (built locally, distroless nonroot), `.cd/deploy.sh` + `smoke.sh` with per-component rollback, `deploy/showcase-compose.yaml`, `deploy-cc.sh` `CC_IMAGE_REF`, `docs/DEPLOYMENT.md`); `app/cdtest` stub tests, lint, actionlint and fast tests green; shellcheck/hadolint not run locally, live check (plan Task 18 step 5) not run. Owner must set up the runner, environments and `APP_URL` by hand (docs/DEPLOYMENT.md). Stacked on PR g3.
- PR impl/portal-g5 (2026-11-12): client portal group G5 "Showcase kit" (Tasks 19-20: `scripts/showcase.sh` start/stop/status/link/reset/reset-passwords/selftest reusing `deploy/showcase-compose.yaml` and `history.json`, `app/cdtest/showcase_test.go` with stubbed docker/cloudflared/network.sh, `docs/DEMO_GUIDE.md`, `README.md`); lint and fast tests green, nothing run live (no network, tunnel or users created). `start` refuses without cloudflared (deviates from the plan, which only warned). The PE's "Add simulated competing bids" action (`/act/simulate/T`) has no inbox task in g2, so the guide tells the PE to open that address. Stacked on PR g4.
- PR #21 Phase 8 e2e scenarios (2026-11-09): live run passed locally (707 s) after the cross-peer sync fix; applying code-review fixes (closing-time margins, exact failure reasons in txFail, conflict retry, RegisterBidder errors, chain-relevant tamper check), then CI and merge. Phase 9 (PR #19) merged; flaky KeyHash test fix PR #22 awaits the user's OK to merge; Phase 10 docs PR in progress.
- PR fix/ci-deploy-race-timeout (2026-11-09): main went red twice: deploy-cc.sh checked commit readiness on BPPA's peer before LGED's approval block reached it (now polls every approver's peer, ≤60 s); the CI template never exported INTEGRATION_TIMEOUT_MIN to go test (always 30 min; fixed in ~/dotclaude go/node/python templates + project copy; job gets +15 min), Phase 8 scenarios need >30 min on a 2-vCPU runner → 60.
- PR #5 Phase 6 oracles + B4 (bank re-issue on amend, IBAS cursor, scheduled-amount payments, coi refuses redacted lists): CI green, security review APPROVE; code review running; then the user's OK to merge.
- PR #12 B2 client (D1 3-of-5 defaults, reveal pre-check, read-conflict retry, price not in argv, wipe guard): gosec G404 fixed, main merged, CI running; needs review after #5 lands (demo.sh overlap).
- PR #14 B5 CI: only secrets named in .ci/config INTEGRATION_SECRETS reach stage 5 (template in ~/dotclaude, uncommitted there). GitHub environments not used: private repos need a paid plan.
- PR #15 D3 per-org key bootstrap (openssl per org, only public MSP parts in network/exchange/, cryptogen removed; live up/channel/enroll/deploy/smoke passed locally); needs CI + review. Known limit: CA signs with the org root (no intermediate); HSM documented, not built.
- PR (docs/d1-opening-wording): report §4.4, plan and network README say 3-of-5 per D1; report still 15 pages.
- PR impl/phase-8-e2e: Phase 8 scenario tests (app/e2e/scenario_*_test.go, `//go:build integration`, run inside TestLiveNetworkAndDemo after the demo, before the fault test): lifecycle, all 15 flags, roles, key-level and default policy, deadline edges, threshold opening, cert fingerprint, 5 concurrent bidders on one tender. Compile-checked only (vet); first live run is CI. Not covered: unregistered bidder (needs `enroll --bench`, not enrolled by the harness).
- Phase 9 perf bench (branch impl/phase-9-perf, PR open): app/cmd/pcbd-bench + perf/ (live 7-orderer runs; summary.md). Finding: SubmitBid on one shared tender gets PHANTOM_READ_CONFLICT under concurrency (range scan of bids); decide whether to retry client-side or accept.

## Next
- PR impl/phase-7-portal: pcbd-api (Phase 7) built, live-checked; start: `cd app && go run ./cmd/pcbd-api --network ../network --as civil/public` (demo.sh not changed, other PRs touch it); needs QA browser check + review.
- Merge order: #5 → #12 (merge main, review) → #14, #15, docs PR
- Phases 7–8, 10 (dashboard, more e2e tests, remaining doc fixes below)
- You: report submission (name / student ID / teacher name, check .docx ≤15 pages, zip chaincode/, send email)

## Open questions
- Owner approval pending: downloading `cloudflared` (needed by `showcase.sh start`) and registering the self-hosted CD runner (docs/DEPLOYMENT.md); nothing has been downloaded or registered.
- Portal G5 live check (plan Task 19 step 5: start, sign in, stop, start, reset --yes; tunnel `link`) not run.
- Cloudflare Access (stronger gate, needs account + domain) documented in docs/DEMO_GUIDE.md only, not set up.
- Opening-key trust anchor (PR #4 security re-review): `RegisterOpeningKey`/`GetOpeningKey` added to the chaincode (BPPA registrar, write-once, key policy BPPA AND CAG, `SubmitBid` needs it). `AmendTender` can no longer change the opening key; the registered hash is the trust anchor. Needs the live deploy to take effect, and the plan/report should mention rule R1b (Phase 10).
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
