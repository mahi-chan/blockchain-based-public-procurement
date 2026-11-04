# Requirements Analysis

**Actors.** Procuring Entity (PE) officials; the Head of the Procuring Entity (HOPE) who approves awards; the Tender Opening Committee (TOC) and Tender Evaluation Committee (TEC); bidders; BPPA as regulator, registrar and Review Panel host; oversight bodies (CAG, ACC); oracle operators (banks, Election Commission, RJSC, NBR, Finance Division); and the public.

## Functional requirements

| ID | Actor | The system must ... |
|----|--------|----------------------------------------|
| FR-1 | BPPA | Register organisations and officials, and issue role-bearing certificates (PE official, TOC, TEC, HOPE, auditor). |
| FR-2 | Bidder, BPPA | Register bidders after KYC (NID of owners, trade licence, TIN, RJSC registration, beneficial ownership) and keep only hashes of personal data on-chain (R0). |
| FR-3 | PE | Publish annual procurement plans and tender notices with document hash, deadlines, method and evaluation criteria; reject deadlines shorter than the legal minimum (R1). |
| FR-4 | PE | Record amendments as new versions with reasons; require a deadline extension when an amendment comes late (R2). |
| FR-5 | PE | Commit the official cost estimate as a hash at publication and verify it when revealed (R1, R9). |
| FR-6 | Bidder | Accept sealed bids as hash commitments plus encrypted packages until the deadline, then reject all later submissions (R3). |
| FR-7 | Bidder | Allow modification or withdrawal of a bid before the deadline only (R3, R5). |
| FR-8 | Bank oracle | Verify bid security (bank guarantee or e-payment) and link it to the bid (R4). |
| FR-9 | System | Seal the bid box at the deadline (Merkle root) and give each bidder an inclusion proof (R6). |
| FR-10 | TOC | Open bids only after the opening time and with approval of at least 3 of 5 committee members (R7). |
| FR-11 | Bidder, TOC | Reveal each bid and check it against its commitment; mark mismatches invalid (R8). |
| FR-12 | TEC | Record each evaluation with the signer's identity and declared non-responsive bids, and compute the lowest evaluated responsive bid deterministically (R9). |
| FR-13 | HOPE | Approve the award, notify all bidders and start a standstill period (R10); delegated financial limits are checked by e-GP. |
| FR-14 | Bidder, Review Panel | Accept complaints during the standstill, freeze the award, and record the decision (R11, R12). |
| FR-15 | PE, bank oracle | Issue the notification of award and register the contract when performance security is confirmed (R13, R14). |
| FR-16 | Engineer, monitor, Finance | Approve milestones with multi-party evidence and record payments from iBAS++ (R15, R16). |
| FR-17 | BPPA | Record Debarment Board orders and block debarred firms from bidding (R17). |
| FR-18 | System | Raise automatic red flags (single bid, late amendment, clustered or abnormal prices, late payment) to CAG and ACC (flags). |
| FR-19 | Public | Publish non-confidential data in OCDS format and let anyone verify a document or bid inclusion. |
| FR-20 | CAG, ACC | Provide a complete, signed history of every tender for audit and investigation. |

Non-functional goals follow from these: no bid is readable before opening, no single organisation can alter history, no single site failure stops tendering, commits take seconds, and existing e-GP screens (Bangla and English) are kept.
