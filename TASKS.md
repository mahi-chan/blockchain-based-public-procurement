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
- Phase 3, chaincode part (branch impl/phase-3-chaincode, PR open, not merged): demo time scale via build tag (production stays 86400, `-tags demotime` = 1 day 5 s), CCaaS server mode with mutual TLS from env, Dockerfile (golang:1.27.3-alpine3.24 -> alpine:3.24.3, non-root, GO_TAGS build arg), ccaas/metadata.json + connection.json templates; promoted Tasks 11.1 (COMPLAINT key policy BPPA AND CAG) and 11.2 (exact award policy PE AND BPPA AND (CAG OR ACC) as a hand-built SignaturePolicyEnvelope on a separate AWARD(tenderID) key created at PublishTender; R9, R10, R13, R14 write AWARD, never TENDER; complaints (including UPHELD) write COMPLAINT keys only, UNDER_REVIEW and the reverted award are derived per evaluation round, so the PE has no complaint veto; GetTender returns a merged view with the unchanged JSON shape). Review fixes applied: oversight MSPs cannot publish, PEM validated at startup, BIDDER role only from BPPAMSP, tests independent of the time scale (also run with -tags demotime), endorsement matrix in chaincode/README.md. 11.3 (clock-skew check) left out. Go tests 83.6% coverage.
- Waiting on Docker access: Task 3.3 run (image build, package, install, approve, commit) and Task 3.4 (peer-CLI smoke test). Image build was not attempted.
- Implementing the runnable system: plan in docs/IMPLEMENTATION_PLAN.md (Phases 0–11; MVP = Phases 0–4, about 15–20 h, ends with `./scripts/demo.sh` running a full tender lifecycle on a live Fabric network). No phase started yet.

## Next
- Phase 0: you run `sudo usermod -aG docker bot13` and log in again (Docker 29.9.2 is installed but this user can't reach the daemon); then install Fabric 3.x binaries and images into ~/fabric
- Phases 1–4 (MVP) via coder subagent, one phase at a time, using each phase's "How to dispatch" brief
- You: fill name / student ID / teacher name, open the .docx in Word to confirm ≤15 pages, zip chaincode/, send email

## Open questions
- Phase 3 report text for Phase 10: report section 5.4 lists oracle facts (R4, R14, R16) as BPPA AND BCC, but R14 (RecordPerformanceSecurity) now writes the AWARD key and so needs PE AND BPPA AND (CAG OR ACC); the report also still says award fields are kept inside the tender record and a production version would use a separate AWARD key, which the chaincode now does. Update both lines when the report is next touched. Also: key-level policies bind only after a key exists, so key-creating transactions (PublishTender, FileComplaint) rely on the chaincode-level policy BPPA AND BCC.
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
