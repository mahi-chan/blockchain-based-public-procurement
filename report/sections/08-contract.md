# Smart Contract Design

The procurement chaincode (Go, Fabric contract API) is the rulebook of the system. It turns the steps of the Public Procurement Rules into conditions that every endorsing peer checks independently. Figure 6 shows the tender life cycle as a state machine; each transition is guarded by one of the rules below. Day counts and percentages are configurable parameters to be set from the schedules of the Public Procurement Rules 2025 {ppr2025}; the values shown are illustrative.

![Figure 6. Tender state machine; labels show the rule that causes each transition](diagrams/fig7-state-machine.png){width=3.5in}

## IF-THEN-WHEN logic

"Now" is always the transaction timestamp, never the peer's local clock. "Role" is the `role` attribute in the caller's certificate. A failed IF condition rejects the transaction, and nothing is written. The exception is where a red flag must survive: there the rule records the problem without returning an error.

| Rule (function) | WHEN | IF | THEN | ELSE |
|--------------|----------|----------------------|------------------------|------------|
| R0 RegisterBidder | BPPA registrar enrols a firm | role = REGISTRAR at BPPA; ID unused; KYC verified by registry oracle | Bidder ACTIVE | Reject |
| R1 PublishTender | PE official publishes | role = PE_OFFICIAL; closingAt − now ≥ minimum period for the method (configurable; illustrative OTM 28 d, LTM 14 d, RFQ 7 d); openingAt ≥ closingAt; docHash and estimate commitment are valid hashes | Tender PUBLISHED, version 1; key-level policy "PE AND BPPA" set; event TenderPublished | Reject |
| R2 AmendTender | PE issues addendum | same PE; status PUBLISHED; now < closingAt; new deadline not earlier | Version++, new docHash; **if** amendment falls in last 7 days **then** deadline must move to ≥ now + 7 d and flag LATE_AMENDMENT | Reject |
| R3 SubmitBid | Bidder submits | role = BIDDER; bidder ACTIVE and not debarred; status PUBLISHED; now < closingAt; commitment is a 64-hex hash | Store or replace own bid as COMMITTED; event BidCommitted (no price) | Reject (late, debarred, unregistered) |
| R4 RecordBidSecurity | Bank oracle attests guarantee | caller = ORACLE_BANK; bid COMMITTED; amount ≥ required; valid ≥ closing + 120 d; now < openingAt | securityVerified = true | Reject; bid later excluded |
| R5 WithdrawBid | Bidder withdraws | own bid COMMITTED; now < closingAt | Bid WITHDRAWN | Reject |
| R6 CloseTender | Any party after deadline | status PUBLISHED; now ≥ closingAt | Merkle root over sorted commitments stored as SEAL; status CLOSED; 1 bid → flag SINGLE_BID; fewer than minimum → flag BELOW_MIN_BIDDERS | 0 bids → FAILED + flag NO_BIDS |
| R7 ApproveOpening | TOC member approves | role = TOC_MEMBER; status CLOSED; now ≥ openingAt; member not counted yet | Record approval; at 3 distinct approvals → OPENED (key shares released off-chain) | Wait |
| R8 RevealBid | Bidder or TOC reveals | status OPENED; bid COMMITTED | **if** SHA-256(tag ∥ tender ∥ bidder ∥ price ∥ salt) = C **then** REVEALED with price | Bidder's own reveal: INVALID + flag COMMITMENT_MISMATCH (recorded, not an error); a TOC reveal that does not match is rejected |
| R9 FinalizeEvaluation | TEC chair submits evaluation | role = TEC_CHAIR of PE; OPENED; revealed estimate matches commitment; all bids revealed or reveal window (3 d) over | Unrevealed bids → INVALID; candidates = revealed, security-verified, responsive, not debarred; winner = lowest price (tie: earliest submission, then bidder ID); flags ABNORMALLY_LOW (< 80% of estimate), ABOVE_ESTIMATE (> 110%), PRICE_CLUSTER (spread < 1% with ≥ 3 bids); status EVALUATED | No candidate → FAILED + flag |
| R10 ApproveAward | HOPE approves | role = HOPE of PE; status EVALUATED | AWARD_PROPOSED; standstill ends now + 7 d; event NotificationOfIntention | Reject |
| R11 FileComplaint | Bidder complains | bidder bid on this tender; now < standstill end | Complaint OPEN; status UNDER_REVIEW (award frozen) | Reject |
| R12 ResolveComplaint | Review Panel decides | role = REVIEW_PANEL at BPPA; complaint OPEN | UPHELD → back to OPENED for re-evaluation, other complaints MOOT; DISMISSED → AWARD_PROPOSED when no complaint remains open | Reject |
| R13 FinalizeAward | Any party after standstill | AWARD_PROPOSED; now ≥ standstill end; no open complaint | AWARDED; event NOAIssued | Reject |
| R14 RecordPerformanceSecurity | Bank oracle attests | AWARDED; now ≤ award + 28 d | CONTRACTED | Reject; after 28 d FlagAwardLapsed records AWARD_LAPSED |
| R15 ApproveMilestone | Engineer / monitor / PE sign | CONTRACTED; ≥ 2 distinct roles approve with evidence hash | Milestone APPROVED; event PaymentRequested | Wait |
| R16 RecordPayment | iBAS++ oracle confirms | caller = ORACLE_IBAS; milestone APPROVED | PAID; paid > 30 d after approval → flag LATE_PAYMENT | Reject |
| R17 DebarBidder | Debarment Board order | role = REGISTRAR at BPPA records the order; later date than any current debarment | Bidder DEBARRED until date; excluded at R3 and R9 | Reject |

Two rules carry most of the anti-corruption weight. R6 seals the bid box at the deadline, so no bid can be added, removed or changed afterwards, even by an administrator. R9 makes award selection deterministic and reproducible: every endorsing peer of the PE, BPPA and an auditor recomputes the winner from the same revealed data. A dishonest committee can still declare a bid non-responsive, but the chaincode records the list of excluded bidders under the chair's signature, where auditors and the Review Panel can see it.

The flags do not block a tender. They turn patterns known from procurement-integrity research into an automatic, tamper-proof audit queue for CAG and ACC.

## Oracle requirements

Chaincode cannot call external systems, because every peer must reach the same result. External facts therefore enter as signed transactions from oracle organisations.

| Oracle | Source | Data provided | Used by | Trust control |
|---|---|---|---|---|
| Time | Endorsing peers' NTP-synchronised clocks | At endorsement time only, each endorser rejects a proposal whose timestamp is more than ±30 s from its clock; chaincode logic and validation use only the signed timestamp | R1–R16 | Endorsers from ≥ 2 organisations must agree, so backdating needs collusion |
| Bank guarantee | Issuing scheduled banks via Bangladesh Bank oracle node | Bid / performance security reference, amount, validity | R4, R14 | Signed by issuing bank and oracle node; replay-protected by guarantee reference |
| Identity and registry | Election Commission NID, RJSC, NBR e-TIN, trade-licence authority | KYC result for bidder owners and firm | R0 | Result hashed; raw data in private collection |
| Schedule of rates | PWD / LGED rate schedules | Reference unit prices | Estimate checks, R9 flags | Versioned and hash-anchored |
| Inspection | Engineers, third-party monitors, geo-tagged photo hashes | Milestone completion evidence | R15 | 2-of-3 independent signers |
| Payment | Finance Division iBAS++ {ibas} | Payment reference and date | R16 | Signed by Finance Division oracle |

Every attestation carries the oracle's signature, a unique reference and an expiry time, so a stale or replayed attestation is rejected. Where two independent sources exist, both are required (M-of-N). If an oracle is unavailable, a manual override needs BPPA and CAG signatures and is itself flagged.

Figure 7 shows how the actors and oracles interact with the chaincode over the life of one tender; the sealed-bid steps (commit, seal, threshold opening, reveal) are its core.

![Figure 7. Smart contract interaction across the tender life cycle](diagrams/fig8-contract-interaction.png){width=5.2in}

## Failure modes

| Failure mode | Effect if unhandled | Mitigation in the design |
|---|---|---|
| Clock manipulation to accept a late bid | Favoured bidder sees others first | Timestamp checked by endorsers of 2+ orgs; seal at R6 is final |
| Early leakage of bid prices | Rigged undercutting | Only hashes on-chain; packages encrypted; 3-of-5 threshold opening |
| Bidder refuses to reveal, or the package does not match the commitment | Strategic withdrawal | TOC reveals from the decrypted package; a bid that still cannot be opened becomes INVALID (NOT_REVEALED) and its security is forfeited |
| Oracle offline, lying or compromised | Stalls or false facts | Signed, expiring attestations; M-of-N sources; logged BPPA + CAG override |
| Cartel of bidders (bid rotation, cover bids) | Inflated prices | Cannot be prevented on-chain; PRICE_CLUSTER and history analytics alert ACC |
| Collusion of officials who run nodes | Altered records | BFT tolerates 2 of 7 orderers; multi-org endorsement; public anchoring |
| Chaincode bug | Wrong awards | Unit tests, code audit; upgrades need BPPA, CAG and ACC plus a majority under the lifecycle policy |
| Private key stolen | Impersonation | Hardware tokens, PINs, CRL revocation, short certificate lifetimes |
| MVCC conflicts at the deadline rush | Valid bids rejected | One key per bid (no shared counter), client retry before deadline |
| IPFS file unavailable | Bid cannot be opened | Replication factor 3 across orgs; CID check on retrieval |
| Fake inspection reports | Payment for undone work | 2-of-3 independent attestations, geo-tagged evidence, random audits |
| Non-deterministic chaincode (Go map order, local time) | Endorsers disagree | Transaction time only, sorted keys, integer arithmetic, no external calls |

## Implementation

The rules are implemented in Go chaincode submitted with this report (`chaincode/`, contract `ProcureContract`, built on fabric-contract-api-go v2.2.4). Each rule ID R0–R17 is an exported function of the same name, and the code also provides queries including `GetInclusionProof` and `VerifyInclusion` for the bid seal. The 93 test functions cover:
- the full life cycle up to payment;
- late, debarred and unregistered bidders;
- commitment mismatch;
- Merkle proofs for odd and even bid counts;
- late amendments;
- complaints blocking the award;
- deterministic tie-breaking and identical world state on replay.

All tests pass with 85% statement coverage. The test ledger reproduces Fabric's rule that a transaction cannot read its own uncommitted writes, and it checks that failed transactions leave no state behind. The chaincode is deployed on a live Fabric 3.1.5 network (seven orderers, six peers, one host, TLS), and CI runs end-to-end tests against it covering every flag, the endorsement policies, the threshold opening and concurrent bidding.