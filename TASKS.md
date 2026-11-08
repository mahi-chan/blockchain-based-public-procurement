# TASKS — Topic 15: Public Procurement Transparency (ProcureChain-BD)

Deadline: 5 Nov 2026 · Submit to kazi@cse.ku.ac.bd (subject: "MSc <student id>, <title>")
Plan: ~/.claude/plans/home-bot13-downloads-assignment-pdf-i-n-encapsulated-eclipse.md

## System status: design + chaincode only, no running system
Deliverable is the report (required) plus optional compilable chaincode. Nothing is deployed or runnable end to end.
- Built: Go chaincode (`chaincode/`) that compiles and passes unit tests against an in-memory fake stub/identity (no real peer, orderer or ledger).
- Not built: Hyperledger Fabric network (peers, Raft/BFT orderers, CAs, channel; Docker unavailable), chaincode deployment, client app / UI / REST API, off-chain parts (threshold decryption of bids, IPFS document storage, bank and IBAS oracles, conflict-of-interest checks), performance measurements.
- Report §5–§8 describe the network, consensus and contract as a design; the report and chaincode/README.md state that it is not deployed.

## Done
- Tooling: Python venv ~/.venvs/procurechain (python-docx, pypandoc_binary/pandoc 3.9); Go 1.27.3 at ~/.local/go
- Research + verified citations: report/research-notes.md (PPR 2025 now in force; CPI 2025 = 24, rank 150; TIB 2025 top-5% = 61.31%)
- 8 diagrams rendered (fig3 sealed-bid dropped from the report for page budget; source kept)
- Report sections 1–9 + references; build: `cd report && ~/.venvs/procurechain/bin/python build_docx.py`; page preview: `report/build/preview.sh` (15 pages)
- Chaincode (code only, unit-tested, not deployed): chaincode/ — gofmt clean, go build/vet OK, `go test -buildvcs=false ./... -cover` → ok, 83.4% coverage, 37 tests
- submission/email-draft.txt

- Peer review (est. 84/100 before fixes): all 12 must-fix items applied (citation placement, enforceable key-level endorsement policies, ACC endorsing peer, explicit governance policy, collision-resistance binding, bidder pseudonyms, TOC/BPPA/CAG key shares, time-check wording, rule gaps, FR→rule tags)
- Code review: 1 high + 3 medium + 2 low fixed; fake ledger now hides own writes like Fabric; 37 tests, 83.4% coverage
- Prose scan for AI-writing tells (targeted grep, not a full humanizer pass); final build 15 preview pages, 7 figures, 16 tables, 32 references all cited
- Private GitHub repo: https://github.com/mahi-chan/assignment (compiled binary and preview builds are gitignored)

## In progress
- Implementing the runnable system: plan in docs/IMPLEMENTATION_PLAN.md (Phases 0–11; MVP = Phases 0–4, about 15–20 h, ends with `./scripts/demo.sh` running a full tender lifecycle on a live Fabric network). Phases 1–2 authored (branch impl/phase-1-2-network, network/**): live verification pending Docker access + Fabric 3.1.5 binaries. `python3 network/tests/static_check.py` passes offline (140 checks); not yet run: cryptogen, configtxgen, containers, osnadmin join, peer join, discovery, CA enrollment (plan Task 1.1 Step 4, Task 1.2 Steps 4–7, Task 2.1 Steps 3–5). Deviations: pins in network/versions.env (hook protects `.env*`; `git mv` to `.env` if wanted), secrets template network/env.local.example, CA TLS on (plan said off), Channel capability V3_0 only (Orderer V2_0, Application V2_5 as in the Fabric sample).

## Next
- Run Task 1.1/1.2/2.1 verification steps once Docker + binaries exist (`./network/network.sh up && ./network/network.sh channel && ./network/network.sh enroll`); fix whatever the live run exposes
- Phase 0: you run `sudo usermod -aG docker bot13` and log in again (Docker 29.9.2 is installed but this user can't reach the daemon); then install Fabric 3.x binaries and images into ~/fabric
- Phases 1–4 (MVP) via coder subagent, one phase at a time, using each phase's "How to dispatch" brief
- You: fill name / student ID / teacher name, open the .docx in Word to confirm ≤15 pages, zip chaincode/, send email

## Open questions
- Phase 10 doc fixes for docs/IMPLEMENTATION_PLAN.md (not edited by the network branch, out of scope): lines 136–137 (channel policies) — Fabric lets one identity satisfy one principal, so the plan's `AND(BPPA,CAG,ACC,OutOf(…incl. BPPA,CAG,ACC…))` forms are unsatisfiable. Implemented instead: Admins `AND(BPPA,CAG,ACC,OutOf(2,BCC,Civil,BankOracle,Finance,LGED))` and Endorsement/LifecycleEndorsement `AND(BPPA,CAG,ACC,OutOf(2,BCC,LGED))` (5 of 8 orgs; Civil is an observer, bb/finance have no peer). Phase 3 `deploy` must therefore collect approvals from BPPA, CAG, ACC, BCC and LGED. Phase 3 `deploy` must pass `--signature-policy` explicitly (BPPA AND BCC per plan) and collect approvals from BPPA, CAG, ACC, BCC, LGED. Lines 64, 366, 385: CA TLS is now ON, bootstrap credentials come from a generated config file (no `-b admin:adminpw`).
- Implementation (see docs/IMPLEMENTATION_PLAN.md, Open questions): award endorsement policy (PE AND BPPA AND CAG vs exact OR), demo time scale (1 day = 5 s), Fabric version (3.1.1 assumed), Caliper vs Go load generator, commit per phase on impl/phase-N branches or not
- Does the course expect a running demo (deployed Fabric test network)? The assignment brief lists code as optional, so none was built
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
