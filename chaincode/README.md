# ProcureChain-BD chaincode

Hyperledger Fabric chaincode (Go, `fabric-contract-api-go/v2`) for the MSc assignment
"ProcureChain-BD: blockchain for public procurement transparency in Bangladesh".
It records the tender life cycle (publication, sealed bids, Merkle-sealed bid set, opening,
reveal, evaluation, standstill, complaints, award, and optionally contract and payment
milestones) and raises transparency flags when procurement red-flag conditions occur.

## Build and test

```sh
export PATH=$HOME/.local/go/bin:$PATH
gofmt -l .                       # prints nothing
go build -buildvcs=false ./...
go vet ./...
go build -buildvcs=false -tags demotime ./...   # accelerated demo time scale, see below
go test -buildvcs=false ./... -cover       # never with -tags demotime
```

Module path `procurechain`, package `main`. Contract name `ProcureContract`.
Tests use an in-memory fake stub and fake client identity (`fakes_test.go`), no Fabric network.

## Time scale

`SecondsPerDay` is 86400 in every normal build (`timescale.go`, `//go:build !demotime`). The only other value,
1 day = 5 s, lives in `timescale_demo.go` under `//go:build demotime` and exists to run a whole tender
life cycle in minutes on a demo network. It is never the default; the unit tests must be run without the tag.

## Running as chaincode-as-a-service (CCaaS)

`main.go` serves the chaincode over gRPC when `CHAINCODE_SERVER_ADDRESS` is set; otherwise it starts the classic way.

| Variable | Meaning |
|---|---|
| `CHAINCODE_SERVER_ADDRESS` | listen address, e.g. `0.0.0.0:9999` (enables CCaaS) |
| `CHAINCODE_ID` | package ID from `peer lifecycle chaincode install` (required with the address) |
| `CHAINCODE_TLS_DISABLED` | `true` turns TLS off (local development only); any other value keeps TLS on |
| `CHAINCODE_TLS_KEY_FILE`, `CHAINCODE_TLS_CERT_FILE` | PEM server key and certificate (TLS on) |
| `CHAINCODE_CLIENT_CA_FILE` | PEM CA that signed the peer's client certificate; the peer is verified (mutual TLS) |

Startup fails if TLS is on and any of the three files is missing or unreadable. `Dockerfile` builds a static binary
(pinned `golang:1.27.3-alpine3.24`, final `alpine:3.24.3`, non-root uid 10001); `--build-arg GO_TAGS=demotime`
builds the demo image. `ccaas/metadata.json` and `ccaas/connection.json` are the package templates: the deploy
tooling must replace the PEM placeholders in `connection.json` and set `address` before packaging.
The chaincode server certificate's subject alternative names must include the host in `address` (`procurechain-ccaas`),
or the peer rejects the connection. Startup parses the key, certificate and client CA and fails with the file name if they are not valid PEM or do not match.
The image build, install and smoke test have not been run yet (they need Docker).

## Determinism rules

* Time only from `stub.GetTxTimestamp()` (unix seconds). No `time.Now()`, randomness or external calls.
* No map iteration influences state or output; slices and keys are sorted explicitly.
* Amounts are `int64` whole BDT. Percentage checks use integer arithmetic (amounts are bounded by `MaxAmount` = 10^15 so products cannot overflow).
* Fabric keeps one event per transaction, so each function emits exactly one event.

## Identity

Role from certificate attribute `role` (BIDDER only from BPPAMSP, which enrols bidders); bidder identity from attribute `bidderId`; member identity
from `GetID()`; organisation from `GetMSPID()`. PE-side roles (PE_OFFICIAL on amend/milestone,
TEC_CHAIR, HOPE) must be in the tender's `PEMSP`. Roles: REGISTRAR, PE_OFFICIAL, BIDDER,
ORACLE_BANK, TOC_MEMBER, TEC_CHAIR, HOPE, REVIEW_PANEL, ENGINEER, MONITOR, ORACLE_IBAS.

## Functions

| Rule | Function | Caller role (MSP) | Key conditions |
|---|---|---|---|
| R0 | `RegisterBidder(bidderID, regNoHash, certFingerprint)` | REGISTRAR (BPPAMSP) | new ID, no `\|` in ID, regNoHash 64-hex; status ACTIVE |
| R1 | `PublishTender(tenderID, title, method, docHash, estimateCommitment, bidSecurityAmount, minBidders, closingAt, openingAt)` | PE_OFFICIAL (PEMSP = caller MSP) | method OTM/LTM/RFQ; `closingAt-now >= MinTenderPeriod[method]`; `openingAt >= closingAt`; hashes 64-hex; rejects an oversight-body MSP (BPPA, CAG, ACC) as PE; sets the TENDER key policy (PEMSP AND BPPAMSP) and creates the AWARD key with its policy; status PUBLISHED, Version 1 |
| R1b | `RegisterOpeningKey(tenderID, pubKeySHA256)`, query `GetOpeningKey(tenderID)` | REGISTRAR (BPPAMSP), the dealer organisation | tender PUBLISHED; 64-hex; write-once (error if registered); stores `OPENINGKEY(tenderID)` {sha256, registeredBy, registeredAt}; key policy BPPAMSP AND CAGMSP; event OpeningKeyRegistered. `SubmitBid` is rejected until a key is registered. The registration has no recovery path: a wrong hash sent by a raw invoke cannot be replaced and makes the tender unbiddable (`pcbd opening register` computes the hash from the file, so only raw invokes are exposed). `AmendTender` never touches it: the registered hash is the trust anchor for the opening key (the PE-written tender document is not) |
| R2 | `AmendTender(tenderID, newDocHash, newClosingAt, reasonHash)` | PE_OFFICIAL (PEMSP) | PUBLISHED; `now < ClosingAt`; `newClosingAt >= ClosingAt`; if `ClosingAt-now < 7d` then `newClosingAt >= now+7d` and flag LATE_AMENDMENT; OpeningAt shifts by the same delta; Version++; bids whose guarantee `validUntil < newClosingAt+120d` lose SecurityVerified |
| R3 | `SubmitBid(tenderID, commitment, packageCID)` | BIDDER | registered, not debarred (`DEBARRED` and `until > now` rejects); PUBLISHED; `now < ClosingAt`; creates or replaces own bid, keeping SecurityVerified |
| R4 | `RecordBidSecurity(tenderID, bidderID, guaranteeRef, amount, validUntil)` | ORACLE_BANK (BankOracleMSP) | bid COMMITTED; `now < OpeningAt`; `amount >= BidSecurityAmount`; `validUntil >= ClosingAt+120d` |
| R5 | `WithdrawBid(tenderID)` | the bidder | bid COMMITTED; PUBLISHED and `now < ClosingAt` |
| R6 | `CloseTender(tenderID)` | anyone | PUBLISHED; `now >= ClosingAt`; stores SEAL; 0 bids: FAILED + NO_BIDS; 1 bid: SINGLE_BID; `< MinBidders`: BELOW_MIN_BIDDERS (tender still CLOSED) |
| R7 | `ApproveOpening(tenderID)` | TOC_MEMBER | CLOSED; `now >= OpeningAt`; distinct member IDs; 3 approvals: OPENED |
| R8 | `RevealBid(tenderID, bidderID, price, salt) -> status` | that bidder or any TOC_MEMBER | OPENED; bid COMMITTED; match: REVEALED; mismatch by the bidder itself: INVALID + COMMITMENT_MISMATCH and **no error** (an error would roll the flag back); mismatch by a TOC_MEMBER: error, bid untouched |
| R9 | `FinalizeEvaluation(tenderID, officialEstimate, estimateSalt, nonResponsive[])` | TEC_CHAIR (PEMSP) | OPENED; estimate commitment must open (else error); unrevealed bids need `now >= OpeningAt+3d`, then INVALID + NOT_REVEALED; candidates REVEALED, SecurityVerified, not listed, not debarred (DEBARRED_EXCLUDED); none: AWARD status FAILED + NO_RESPONSIVE_BID; winner = lowest price, then earliest SubmittedAt, then bidderID; flags ABNORMALLY_LOW, ABOVE_ESTIMATE, PRICE_CLUSTER; writes the AWARD key (status EVALUATED), never TENDER |
| R10 | `ApproveAward(tenderID)` | HOPE (PEMSP) | EVALUATED; writes AWARD: AWARD_PROPOSED, `StandstillEndsAt = now+7d` |
| R11 | `FileComplaint(tenderID, complaintID, groundsHash)` | BIDDER with a bid on the tender | AWARD_PROPOSED or UNDER_REVIEW; `now < StandstillEndsAt`; writes only the new COMPLAINT key (policy BPPAMSP AND CAGMSP); UNDER_REVIEW and OpenComplaints are derived from the OPEN complaints, so the PE's peer is not needed |
| R12 | `ResolveComplaint(tenderID, complaintID, decision, decisionHash)` | REVIEW_PANEL (BPPAMSP) | complaint OPEN; DISMISSED: writes the COMPLAINT key only (tender returns to AWARD_PROPOSED, same standstill end, once no complaint is OPEN); UPHELD: other OPEN complaints MOOT; writes COMPLAINT keys only. The reverted award is derived (see record split), so the PE's peer is not needed |
| R13 | `FinalizeAward(tenderID)` | anyone | AWARD_PROPOSED (so no OPEN complaint); `now >= StandstillEndsAt`; writes AWARD: AWARDED |
| R14 | `RecordPerformanceSecurity(tenderID, ref, amount)` | ORACLE_BANK (BankOracleMSP) | AWARDED; `now <= AwardedAt+28d`: writes AWARD: CONTRACTED, later: error |
| R14b | `FlagAwardLapsed(tenderID)` | anyone | AWARDED and `now > AwardedAt+28d`: flag AWARD_LAPSED |
| R15 | `ApproveMilestone(tenderID, n, evidenceHash)` | ENGINEER, MONITOR or PE_OFFICIAL (PEMSP) | CONTRACTED; each role approves once; 2 distinct roles: APPROVED, event PaymentRequested |
| R16 | `RecordPayment(tenderID, n, paymentRef)` | ORACLE_IBAS (FinanceMSP) | milestone APPROVED: PAID; `now > ApprovedAt+30d`: flag LATE_PAYMENT |
| R17 | `DebarBidder(bidderID, until, orderRef)` | REGISTRAR (BPPAMSP) | `until > now` (and later than the current end if still debarred); status DEBARRED |
| Q | `GetTender`, `GetBid`, `ListBids`, `ListFlags`, `ListComplaints`, `GetMilestone`, `GetSeal`, `GetInclusionProof(tenderID, commitment)`, `VerifyInclusion(tenderID, commitment, proofJSON) -> bool` | anyone | read-only; `VerifyInclusion` checks against the stored seal root |

Statuses: tender PUBLISHED, CLOSED, OPENED, EVALUATED, AWARD_PROPOSED, UNDER_REVIEW, AWARDED, CONTRACTED, FAILED;
bid COMMITTED, WITHDRAWN, REVEALED, INVALID; bidder ACTIVE, DEBARRED.

Events: BidderRegistered, TenderPublished, OpeningKeyRegistered, TenderAmended, BidCommitted, BidSecurityRecorded, BidWithdrawn,
TenderSealed, OpeningApproved, BidRevealed, EvaluationFinalized, NotificationOfIntention, ComplaintFiled,
ComplaintResolved, NOAIssued, BidderDebarred, PerformanceSecurityRecorded, AwardLapsed,
MilestoneApprovalRecorded, PaymentRequested, PaymentRecorded.

Flags: LATE_AMENDMENT, NO_BIDS, SINGLE_BID, BELOW_MIN_BIDDERS, COMMITMENT_MISMATCH, NOT_REVEALED,
DEBARRED_EXCLUDED, NO_RESPONSIVE_BID, ABNORMALLY_LOW, ABOVE_ESTIMATE, PRICE_CLUSTER, AWARD_LAPSED, LATE_PAYMENT.

## Key-level endorsement policies

Set with the shim's state-based endorsement API (the award policy as a hand-built `SignaturePolicyEnvelope`,
because `statebased` can only AND orgs); all principals are `peer` role. The tests decode the stored envelope and check
which sets of signing organisations satisfy it. They use a small hand evaluator with the semantics of Fabric's
`cauthdsl`; the real evaluator is in the full `hyperledger/fabric` module and would add hundreds of dependencies, so it
is not imported.

| Key | Created by | Policy |
|---|---|---|
| `TENDER(tenderID)` | `PublishTender` (R1) | PEMSP AND BPPAMSP |
| `AWARD(tenderID)` | `PublishTender` (R1), as an empty placeholder, policy set in the same transaction | PEMSP AND BPPAMSP AND (CAGMSP OR ACCMSP), i.e. 3-of-3 over [PE, BPPA, 1-of-2(CAG, ACC)] |
| `COMPLAINT(tenderID,complaintID)` | `FileComplaint` (R11) | BPPAMSP AND CAGMSP (also governs `ResolveComplaint`) |
| `OPENINGKEY(tenderID)` | `RegisterOpeningKey` (R1b) | BPPAMSP AND CAGMSP (created under the chaincode-level policy BPPA AND BCC) |

`PublishTender` rejects a caller whose MSP is BPPAMSP, CAGMSP or ACCMSP: the PE must be a separate org, otherwise the
principals of the award policy collapse.

Record split. `TENDER` holds the pre-award life cycle (publication, amendments, close, opening). `AWARD` holds all
award-stage state: status (EVALUATED, AWARD_PROPOSED, AWARDED, CONTRACTED, or FAILED after a failed evaluation),
winner, winning price, official estimate, non-responsive list, `StandstillEndsAt`, `AwardedAt`, `ContractedAt`,
performance security reference. An empty AWARD status means the tender status is still the TENDER one. `GetTender`
returns the merged view in the same JSON shape as before the split; `UNDER_REVIEW` and `openComplaints` are derived
from the OPEN `COMPLAINT` keys while the award is proposed. No award-stage transaction writes `TENDER`, and
`FileComplaint` and `ResolveComplaint` (DISMISSED or UPHELD) write neither `TENDER` nor `AWARD`.

UPHELD revert is derived, not written. `AWARD.cycle` counts evaluation rounds (+1 per `FinalizeEvaluation`) and each
complaint records the round it was filed in. While the award is `AWARD_PROPOSED`, an UPHELD complaint of the current
round makes `GetTender` show the tender at its own status (OPENED) with winner, price, standstill and non-responsive list
cleared; `FinalizeEvaluation` then accepts a re-evaluation, which starts a new round so the old UPHELD complaint no
longer applies. Everything is deterministic (no timestamps are compared).

Clients must read award state through `GetTender` (the merged view), never from the raw `AWARD` key: after an UPHELD
decision the raw record still shows the old `AWARD_PROPOSED` status and winner by design. Flags are keyed without the round, so
a re-evaluation overwrites the previous round's flag with the same code and subject; every flag raised by `FinalizeEvaluation`
prefixes its detail with `round N:` so the audit trail shows which round raised it.

Limits of key-level policies:

* A key-level policy binds only once the key exists. The transaction that creates a key (`PublishTender` for TENDER and
  AWARD, `FileComplaint` for COMPLAINT) is endorsed under the chaincode-level policy (BPPA AND BCC), which is therefore
  trusted for key creation.
* The PE has no veto over complaints: `FileComplaint` and both decisions of `ResolveComplaint` need only BPPA, BCC or CAG
  peers. The PE's peers can still stall R9, R10, R13 and R14 (liveness) by withholding endorsement.
* Residual trust boundaries: evaluation inputs (BID, SEAL, bid security from R4, reveals) are written under the chaincode-level
  policy BPPA AND BCC, not the award policy. The transaction timestamp is client-supplied and only bounded by the endorsers'
  clocks (about +-15 minutes in practice; not checked in this chaincode), and under `-tags demotime` that error is worth
  hundreds of demo days. Bidders are accepted only from BPPAMSP; PE_OFFICIAL is bound to the tender's PEMSP after publication. TOC members (`ApproveOpening`, and the `RevealBid` TOC path) must belong to the tender's PEMSP, BPPAMSP or CAGMSP.
* R14 now needs the AWARD policy rather than BPPA AND BCC as report section 5.4 lists for oracle facts.

### Endorsement matrix

Whose peers must endorse, per function. A transaction must satisfy the policy of every key it writes; keys without a
key-level policy (new keys, BID, BIDDER, FLAG, SEAL, MILESTONE) fall under the chaincode-level policy BPPA AND BCC.

| Function | Keys written | Orgs whose peers must endorse |
|---|---|---|
| `RegisterBidder`, `DebarBidder` | BIDDER | BPPA, BCC |
| `PublishTender` | TENDER, AWARD (both new) | BPPA, BCC |
| `RegisterOpeningKey` | OPENINGKEY (new) | BPPA, BCC (any later write needs BPPA, CAG) |
| `AmendTender` | TENDER, BID (security reset), FLAG | PE, BPPA, BCC |
| `SubmitBid`, `RecordBidSecurity`, `WithdrawBid`, `RevealBid` | BID (RevealBid also FLAG) | BPPA, BCC |
| `CloseTender` | TENDER, SEAL, FLAG | PE, BPPA, BCC |
| `ApproveOpening` | TENDER | PE, BPPA |
| `FinalizeEvaluation` (R9), including the failed-evaluation branch | BID and FLAG when it invalidates or flags, AWARD (also written when no bid is responsive) | PE, BPPA, (CAG or ACC), and BCC when BID or FLAG is written |
| `ApproveAward` (R10), `FinalizeAward` (R13), `RecordPerformanceSecurity` (R14) | AWARD | PE, BPPA, (CAG or ACC) |
| `FileComplaint` (R11) | COMPLAINT (new) | BPPA, BCC |
| `ResolveComplaint` (R12), DISMISSED or UPHELD | COMPLAINT | BPPA, CAG |
| `FlagAwardLapsed`, `ApproveMilestone`, `RecordPayment` | FLAG, MILESTONE | BPPA, BCC |

PE means the peers of the tender's own `PEMSP`.

## State

Composite keys with JSON values (each has a `docType` field): `TENDER(tenderID)`, `AWARD(tenderID)`, `BIDDER(bidderID)`,
`BID(tenderID,bidderID)`, `OPENINGKEY(tenderID)`, `SEAL(tenderID)`, `COMPLAINT(tenderID,complaintID)`,
`FLAG(tenderID,code,subject)`, `MILESTONE(tenderID,n)` (n zero-padded to 10 digits).
Tender-level flags use the tenderID as `subject`.

## Commitment formats

All hashes are lowercase hex SHA-256.

* Bid: `SHA256("PCBD-BID-v1|" + tenderID + "|" + bidderID + "|" + price + "|" + salt)`; price in decimal; salt is 64 hex chars (32 bytes). IDs must not contain `|`.
* Estimate: `SHA256("PCBD-EST-v1|" + tenderID + "|" + estimate + "|" + salt)`.

## Merkle seal (RFC 6962-style)

* leaf = `SHA256(0x00 || hexdecode(commitment))`; node = `SHA256(0x01 || left || right)`.
* Leaves are sorted by commitment hex before building; an odd node at a level is promoted unchanged.
* `MerkleRoot(leaves)`, `Proof(leaves, index) -> []ProofStep{Hash, Left}` (`Left` = sibling is the left operand), `VerifyProof(leafHash, steps, root)` in `merkle.go`.
* `GetInclusionProof` returns `{commitment, leaf (leaf hash), index, steps, root}`.

## Constants (illustrative; configure per Public Procurement Rules)

| Name | Value |
|---|---|
| MinTenderPeriod | OTM 28 d, LTM 14 d, RFQ 7 d (unknown method rejected) |
| LateAmendmentWindow | 7 d |
| MinExtensionAfterLateAmendment | 7 d |
| OpeningQuorum | 3 |
| RevealWindow | 3 d (after OpeningAt) |
| StandstillPeriod | 7 d |
| AbnormallyLowPct | 20 (price < estimate x 80%) |
| AboveEstimatePct | 10 (price > estimate x 110%) |
| PriceClusterPct | 1 (>= 3 candidates and (max-min) x 100 < min x 1) |
| BidSecurityMinValidity | 120 d after ClosingAt |
| PerformanceSecurityDeadline | 28 d after award |
| PaymentDeadline | 30 d after milestone approval |
| MilestoneApprovals | 2 distinct roles among ENGINEER, MONITOR, PE_OFFICIAL |
| MaxAmount | 10^15 BDT (overflow guard, added) |

## Limitations

* Not deployed to a live Fabric network here (Docker is unavailable); verified with unit tests against an in-memory fake stub only. The key-level endorsement policies are set and checked in tests but not enforced by a real peer.
* The CCaaS image build, install and peer-CLI smoke test have not been run (Docker access pending).
* Threshold decryption of bids is off-chain; `ApproveOpening` only records the k-of-n committee approval.
* Conflict-of-interest checks are off-chain; the chaincode does not know who is related to whom.
* Oracle (bank, IBAS) data is trusted through the oracle's MSP identity and role; no guarantee document or signature is verified on-chain.
* Flags are an append-style audit signal; after an upheld complaint and re-evaluation, flags from the earlier evaluation remain and are not cleared.
* `SubmittedAt` is the time of the latest (re)submission, so replacing a bid moves its tie-break position.
* A bid withdrawn and re-submitted starts with no bid security on record.
* The transaction timestamp is client-supplied; the design relies on endorser clock-skew checks, which are not implemented here.
* `certFingerprint` is stored but not compared to the caller's certificate; the CA is trusted for the `bidderId` attribute.
* Role-only checks for PE_OFFICIAL, TOC_MEMBER, BIDDER, ENGINEER and MONITOR trust the issuing organisation's CA.
* An upheld complaint re-opens evaluation without automatically excluding the previous winner; the TEC chair must do that via `nonResponsive`.
* Query functions are open to any channel member; revealed prices are therefore public to the channel.
