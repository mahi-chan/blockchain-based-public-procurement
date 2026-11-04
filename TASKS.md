# TASKS — Topic 15: Public Procurement Transparency (ProcureChain-BD)

Deadline: 5 Nov 2026 · Submit to kazi@cse.ku.ac.bd (subject: "MSc <student id>, <title>")
Plan: ~/.claude/plans/home-bot13-downloads-assignment-pdf-i-n-encapsulated-eclipse.md

## Done
- Tooling: Python venv ~/.venvs/procurechain (python-docx, pypandoc_binary/pandoc 3.9); Go 1.27.3 at ~/.local/go
- Research + verified citations: report/research-notes.md (PPR 2025 now in force; CPI 2025 = 24, rank 150; TIB 2025 top-5% = 61.31%)
- 8 diagrams rendered (fig3 sealed-bid dropped from the report for page budget; source kept)
- Report sections 1–9 + references; build: `cd report && ~/.venvs/procurechain/bin/python build_docx.py`; page preview: `report/build/preview.sh` (15 pages)
- Chaincode: chaincode/ — gofmt clean, go build/vet OK, `go test -buildvcs=false ./... -cover` → ok, 83.4% coverage, 37 tests
- submission/email-draft.txt

- Peer review (est. 84/100 before fixes): all 12 must-fix items applied (citation placement, enforceable key-level endorsement policies, ACC endorsing peer, explicit governance policy, collision-resistance binding, bidder pseudonyms, TOC/BPPA/CAG key shares, time-check wording, rule gaps, FR→rule tags)
- Code review: 1 high + 3 medium + 2 low fixed; fake ledger now hides own writes like Fabric; 37 tests, 83.4% coverage
- Prose scan for AI-writing tells (targeted grep, not a full humanizer pass); final build 15 preview pages, 7 figures, 16 tables, 32 references all cited

## In progress
- (none)

## Next
- You: fill name / student ID / teacher name, open the .docx in Word to confirm ≤15 pages, zip chaincode/, send email

## Open questions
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
