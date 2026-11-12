# TASKS — Topic 15: Public Procurement Transparency (ProcureChain-BD)

Deadline: 5 Nov 2026 (PASSED; today is 9 Nov 2026, see Open questions) · Submit to kazi@cse.ku.ac.bd (subject: "MSc <student id>, <title>")
Plan: docs/IMPLEMENTATION_PLAN.md (Phases 0–11)

## System status (2026-11-09)
Phases 1–9 are done. Phases 1–7 and 9 are on main; Phase 8 (end-to-end scenario tests, PR #21, branch impl/phase-8-e2e) is landing now.
Phase 10 (this branch, docs/phase-10) updates the root README.md, chaincode/README.md and report sections 05, 06, 08.
Phase 11 (optional design hardening) is not started.

The system is a single-host Fabric 3.1.5 network in Docker: 8 organisations (8 CAs, TLS everywhere), 7 SmartBFT orderers
(f = 2), 6 peers, chaincode as a service with mutual TLS. Keys are per-organisation (openssl, no cryptogen). The opening
key is a 3-of-5 threshold over PE, BPPA, CAG, ACC and BCC. Public portal: `app/cmd/pcbd-api`, loopback by default.
CI runs on every push: lint, unit tests (race, coverage floor 84%), fuzzing, gosec/govulncheck/gitleaks/trivy, then the
live network with scripts/demo.sh, e2e tests, the BFT fault test and the load check.

## Done
- Phases 1–7 and 9 on main (Phase 7 portal #18, Phase 9 perf #19, phantom-read fix #20, flaky KeyHash test fix #22)
- Phase 10 (docs/phase-10): root README.md created (what runs, demo, portal, tests, CI, layout, scale-downs, known limits,
  performance); chaincode/README.md gets a Deploy section; report §5 (scale-down pointer, key-level policy wording),
  §6 (measured throughput sentence), §8 (deployed status, 93 test functions, 85% coverage). Report stays at 15 pages.
- Tooling: Python venv ~/.venvs/procurechain (python-docx, pypandoc_binary/pandoc 3.9); Go 1.27.3 at ~/.local/go
- Research + verified citations: report/research-notes.md (PPR 2025 now in force; CPI 2025 = 24, rank 150; TIB 2025 top-5% = 61.31%)
- Report sections 1–9 + references; build: `cd report && ~/.venvs/procurechain/bin/python build_docx.py`; page preview: `report/build/preview.sh`
- Peer review, code review, prose scan of the report (see git history)
- Private GitHub repo: https://github.com/mahi-chan/assignment
- Client portal 2026-11-10, PR group G1 "Foundation" (Tasks 1-6: showcasetime chaincode build, SubmitTx, state dir/roster/argon2id accounts, sessions/login/CSRF, GOV.UK-style layout + a11y test, custodial pool, /healthz); fast tests green, live check (plan Task 6 step 5, Docker target and `deploy showcase` smoke) not run; CI pending.
- Client portal 2026-11-10, PR group G2 "Journey screens" (Tasks 7-13: internal/procure shared with the CLI, task inbox + tender + audit pages, action framework, PE/registrar/bidder/bank/committee actions, simulated competitors, System page); fast tests green, app coverage 87.1%; live walk-through (plan Task 13 step 6) and FinalizeEvaluation/ApproveAward endorser discovery not run; CI pending. Stacked on PR g1.
- Client portal 2026-11-10, PR group G3 "Live journey" (Tasks 14-15: app/e2e/portal_helpers_test.go harness with mTLS oracles + cookie-jar browser, app/e2e/portal_test.go whole tender through HTTP as 14 separate accounts, wired into TestLiveNetworkAndDemo before the fault test); compile-checked (vet -tags integration,demotime) and fast tests green, never run live; expected 6-8 min of the 60 min CI budget (T closes ~150 s after publish, so the bid steps must finish within it); the plan's 4 tx IDs on the third share became 3 (only simulated B003-B005 auto-reveal). `PCBD_E2E_PORTAL_SMOKE=1 go test -tags integration -run TestPortalSmoke ./e2e/` checks login on a dev network. Stacked on PR g2.
- Client portal 2026-11-12, PR group G4 "CD" (Tasks 17-18: dotclaude CD template copy, `.cd/config`, portal/oracle Dockerfiles (built locally, distroless nonroot), `.cd/deploy.sh` + `smoke.sh` with per-component rollback, `deploy/showcase-compose.yaml`, `deploy-cc.sh` `CC_IMAGE_REF`, `docs/DEPLOYMENT.md`); `app/cdtest` stub tests, lint, actionlint and fast tests green; shellcheck/hadolint not run locally, live check (plan Task 18 step 5) not run. Owner must set up the runner, environments and `APP_URL` by hand (docs/DEPLOYMENT.md). Stacked on PR g3.
- Client portal 2026-11-12, PR group G5 "Showcase kit" (Tasks 19-20: `scripts/showcase.sh` start/stop/status/link/reset/reset-passwords/selftest reusing `deploy/showcase-compose.yaml` and `history.json`, `app/cdtest/showcase_test.go` with stubbed docker/cloudflared/network.sh, `docs/DEMO_GUIDE.md`, `README.md`); lint and fast tests green, nothing run live (no network, tunnel or users created). `start` refuses without cloudflared (deviates from the plan, which only warned). The PE's "Add simulated competing bids" action (`/act/simulate/T`) has no inbox task in g2, so the guide tells the PE to open that address. Stacked on PR g4.

## Decisions (2026-11-05, enterprise defaults)
- Fabric 3.1.5, Fabric CA 1.5.22; all images pinned to exact tags
- Award key-level policy exactly as report (separate AWARD key); complaint policy BPPA AND CAG
- Channel Admins and LifecycleEndorsement: BPPA+CAG+ACC plus a majority of all orgs (5 of 8); lifecycle needs BPPA, CAG, ACC, BCC, LGED; chaincode definition uses its own --signature-policy BPPA AND BCC
- Production build uses real days; 1 day = 5 s only under `-tags demotime`
- TLS everywhere incl. CAs; CA registrars limited to client identities with role,bidderId; generated secrets gitignored; host ports on 127.0.0.1
- Go load generator for Phase 9 (no Node/Caliper)
- Sealed bids: 3-of-5 opening (D1), bid privacy before opening (D2), per-org keys (D3)
- Branch + PR per phase, code-reviewer + security-reviewer before merge; merging needs the user's OK

## In progress
- Nothing in flight. Client portal + CD + showcase kit (plan docs/superpowers/plans/2026-11-10-client-portal-and-cd.md, PRs #26-#30) reviewed and merged 2026-11-12; live portal journey runs in CI stage 5. Not yet run: scripts/showcase.sh against a live network, and any CD deploy (needs the self-hosted runner).

## Next
- Report, next revision (not in Phase 10 scope): §4 and §5.4 do not yet describe rule R1b (opening-key registration, write-once) or the
  COMPLAINT and AWARD key policies in full. §8 still says "R0–R17" but the code also has R0b, R0c, R1b, R14b, R18, R19.
  The §5.4 R14 row and the plan's doc fixes (docs/IMPLEMENTATION_PLAN.md lines 64, 136–137, 366, 385) were not re-checked here.
- Report submission: name / student ID / teacher name, check the .docx is ≤15 pages, zip chaincode/, send the email
- Optional: remote showcase for the teacher (cloudflared quick tunnel + scripts/showcase.sh + docs/DEMO_GUIDE.md), awaiting the user's go-ahead to download cloudflared.
- Phase 11 items are optional; pick any (11.3 endorsement clock check, 11.4 3-node IPFS, 11.5 DKG, 11.6 anchoring)

## Open questions
- Owner approval pending: downloading `cloudflared` (needed by `showcase.sh start`) and registering the self-hosted CD runner (docs/DEPLOYMENT.md); nothing has been downloaded or registered.
- Portal G5 live check (plan Task 19 step 5: start, sign in, stop, start, reset --yes; tunnel `link`) not run.
- Cloudflare Access (stronger gate, needs account + domain) documented in docs/DEMO_GUIDE.md only, not set up.
- Deadline: the 5 Nov 2026 submission date has passed. Confirm the new submission date (and whether a late submission is accepted) with the user.
- Name, student ID, course code/title for cover and email subject
- Teacher's full name for "Submitted to"
- Confirm "Computer Science and Engineering Discipline, Khulna University" wording
- Course AI-use policy (add a disclosure line if required)
- PPR 2025 day-counts (tender period, standstill, performance security) not verified; report marks them as configurable/illustrative
- Opening-key trust anchor: the registered hash (R1b) is the trust anchor; the report must mention it (see Next).
- Known limit (accepted): no proof that a bid package encrypts the committed bid, so a bidder can upload a garbage package and get a last look before deciding to reveal. Mitigation: bid-security forfeiture for unrevealed bids; future work: verifiable encryption / NIZK.
- Dealer split: keygen runs on a neutral organisation's machine and its copies are shredded (network/README.md); DKG is Task 11.5.
- Single host: all measured numbers are indicative and not capacity figures (perf/results/summary.md).

## Rubric checklist
| Criterion | Where | Evidence |
|---|---|---|
| Problem 10% | §1 | BPPA/TIB/CPI facts, 6 limitations, why blockchain |
| Requirements 10% | §2 | FR-1..FR-20 table with rule tags + NFR line |
| Design 15% | §3 | 3 comparison tables, Fig 1 architecture, Fig 2 data flow |
| Crypto 10% | §4 | SHA-256 uses, ECDSA P-256, key table, threshold opening |
| Network 10% | §5 | node table, Fig 3 topology, protocols, endorsement policies |
| Consensus 10% | §6 | why BFT, 10-step flow, Fig 4, fault-tolerance table, measured load |
| Data structure 10% | §7 | header/tx tables, world-state schema, Merkle uses, Fig 5 |
| Smart contract 25% | §8 | Fig 6 state machine, R0–R17 rule table, oracle table, failure modes, Fig 7, deployed code |
