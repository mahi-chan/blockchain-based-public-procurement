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

### Deploy

The chaincode runs on the single-host Fabric 3.1.5 network in `network/` (details in `network/README.md`):

```sh
network/network.sh up            # crypto, CAs, orderers, peers, CouchDB, IPFS
network/network.sh channel       # join channel `procurement`
network/network.sh enroll        # users of network/users.csv, with role attributes
network/network.sh deploy demo   # CCaaS image with 1 day = 5 s; omit `demo` for the production time scale
network/network.sh smoke         # peer-CLI checks, including key-level policy enforcement
```

Chaincode-as-a-service runs in one container per peer organisation, with mutual TLS. The chaincode-level policy is
BPPA AND BCC. The key-level policies in the next section are enforced by the real peers, and the smoke test checks them.

Module path `procurechain`, package `main`. Contract name `ProcureContract`.
Tests use an in-memory fake stub and fake client identity (`fakes_test.go`), no Fabric network.

## Time scale

`SecondsPerDay` is 86400 in every normal build (`timescale.go`, `//go:build !demotime`). The only other value,
1 day = 5 s, lives in `timescale_demo.go` under `//go:build demotime` and exists to run a whole tender
life cycle in minutes on a demo network. It is never the default; the unit tests must be run without the tag.
The tag also shortens `SkewGrace` (2 s) and `RevealWindow` (180 s). A `demotime` binary refuses to start unless
`PCBD_ALLOW_DEMOTIME=1` is set (the demo compose file sets it), so a demo image cannot run on a real network by accident.

## Running as chaincode-as-a-service (CCaaS)

`main.go` serves the chaincode over gRPC when `CHAINCODE_SERVER_ADDRESS` is set; otherwise it starts the classic way.

| Variable | Meaning |
|---|---|
| `CHAINCODE_SERVER_ADDRESS` | listen address, e.g. `0.0.0.0:9999` (enables CCaaS) |
| `CHAINCODE_ID` | package ID from `peer lifecycle chaincode install` (required with the address) |
| `CHAINCODE_TLS_DISABLED` | `true` turns TLS off (local development only); any other value keeps TLS on |
| `CHAINCODE_TLS_KEY_FILE`, `CHAINCODE_TLS_CERT_FILE` | PEM server key and certificate (TLS on) |
| `CHAINCODE_CLIENT_CA_FILE` | PEM CA that signed the peer's client certificate; the peer is verified (mutual TLS) |
| `PCBD_ALLOW_DEMOTIME` | must be `1` for a `demotime` build to start; ignored by the production build |

Startup fails if TLS is on and any of the three files is missing or unreadable. `Dockerfile` builds a static binary
(pinned `golang:1.27.4-alpine3.24`, final `alpine:3.24.3`, non-root uid 10001); `--build-arg GO_TAGS=demotime`
builds the demo image. `ccaas/metadata.json` and `ccaas/connection.json` are the package templates: the deploy
tooling must replace the PEM placeholders in `connection.json` and set `address` before packaging.
The chaincode server certificate's subject alternative names must include the host in `address` (`procurechain-ccaas`),
or the peer rejects the connection. Startup parses the key, certificate and client CA and fails with the file name if they are not valid PEM or do not match.

## Determinism rules

* Time only from `stub.GetTxTimestamp()` (unix seconds). No `time.Now()`, randomness or external calls.
* No map iteration influences state or output; slices and keys are sorted explicitly.
* Amounts are `int64` whole BDT. Percentage checks use integer arithmetic (amounts are bounded by `MaxAmount` = 10^15 so products cannot overflow).
* Fabric keeps one event per transaction, so each function emits exactly one event.

## Identity

Role from certificate attribute `role` (BIDDER only from BPPAMSP, which enrols bidders); bidder identity from attribute `bidderId`; member identity
from `GetID()`; organisation from `GetMSPID()`. PE-side roles (PE_OFFICIAL on amend, ENGINEER on milestones,
TEC_CHAIR, HOPE) must be in the tender's `PEMSP`; MONITOR must be in CivilMSP. A bidder's certificate must hash (SHA-256 of
the DER) to the `certFingerprint` registered for its `bidderId` (checked in `SubmitBid` and the bidder's own `RevealBid`). Roles: REGISTRAR, PE_OFFICIAL, BIDDER,
ORACLE_BANK, TOC_MEMBER, TEC_CHAIR, HOPE, REVIEW_PANEL, ENGINEER, MONITOR, ORACLE_IBAS.

## Functions

| Rule | Function | Caller role (MSP) | Key conditions |
|---|---|---|---|
| R0 | `RegisterBidder(bidderID, regNoHash, certFingerprint)` | REGISTRAR (BPPAMSP) | new ID, no `\|` in ID, regNoHash and certFingerprint 64-hex (SHA-256 of the certificate DER); sets the BIDDER key policy BPPAMSP AND CAGMSP; status ACTIVE |
| R0c | `UpdateBidderCert(bidderID, newCertFingerprint, reasonHash)` | REGISTRAR (BPPAMSP) | bidder registered; both 64-hex; the new fingerprint must differ from the current one; refused while the bidder has a COMMITTED bid on a PUBLISHED or CLOSED tender (wait for opening or withdraw first); BIDDER key policy BPPAMSP AND CAGMSP (set on register and on update); replaces `certFingerprint` and appends {old, new, at, by, reasonHash} to `certHistory`; status and debarment untouched; event BidderCertUpdated; call it after a bidder's certificate is re-enrolled |
| R0b | `RegisterProcuringEntity(mspID)`, `RevokeProcuringEntity(mspID)` | REGISTRAR (BPPAMSP) | allow-list entry `PROCURINGENTITY(mspID)` {active}; registering is idempotent; reserved MSPs (BPPA, CAG, ACC, BCC, Civil, Bank, Finance) are refused; key policy BPPAMSP AND CAGMSP; revoking only stops new tenders |
| R1 | `PublishTender(tenderID, title, method, docHash, estimateCommitment, bidSecurityAmount, minBidders, closingAt, openingAt)` | PE_OFFICIAL (PEMSP = caller MSP) | caller MSP must be an active allow-list entry (R0b); method OTM/LTM/RFQ; `closingAt` and `openingAt` in `(now, now+10y]`; `closingAt-now >= MinTenderPeriod[method]`; `openingAt >= closingAt`; hashes 64-hex; rejects an oversight-body MSP as PE; sets the TENDER key policy (PEMSP AND BPPAMSP AND CAGMSP) and creates the AWARD key with its policy; status PUBLISHED, Version 1 |
| R1b | `RegisterOpeningKey(tenderID, pubKeySHA256)`, query `GetOpeningKey(tenderID)` | REGISTRAR (BPPAMSP), the dealer organisation | tender PUBLISHED; 64-hex; write-once (error if registered); stores `OPENINGKEY(tenderID)` {sha256, registeredBy, registeredAt}; key policy BPPAMSP AND CAGMSP; event OpeningKeyRegistered. `SubmitBid` is rejected until a key is registered. The registration has no recovery path: a wrong hash sent by a raw invoke cannot be replaced and makes the tender unbiddable (`pcbd opening register` computes the hash from the file, so only raw invokes are exposed). `AmendTender` never touches it: the registered hash is the trust anchor for the opening key (the PE-written tender document is not) |
| R2 | `AmendTender(tenderID, newDocHash, newClosingAt, reasonHash)` | PE_OFFICIAL (PEMSP) | PUBLISHED; `now < ClosingAt`; `newClosingAt >= ClosingAt` and within `now+10y` (also the shifted OpeningAt); if `ClosingAt-now < 7d` then `newClosingAt >= now+7d` and flag LATE_AMENDMENT (subject `tenderID@v<version>`, one flag per amendment); OpeningAt shifts by the same delta; Version++; bids whose guarantee `validUntil < newClosingAt+120d` lose SecurityVerified |
| R3 | `SubmitBid(tenderID, commitment, packageCID)` | BIDDER | registered, certificate matches the registered fingerprint, not debarred (`DEBARRED` and `until > now` rejects); PUBLISHED; `now < ClosingAt`; the commitment must not already be used by another bidder's bid (point read of `BIDCOMMIT(tenderID,commitment)`, no range scan, so concurrent bidders on one tender do not hit PHANTOM_READ_CONFLICT); creates or replaces own bid, keeping SecurityVerified |
| R4 | `RecordBidSecurity(tenderID, bidderID, guaranteeRef, amount, validUntil)` | ORACLE_BANK (BankOracleMSP) | bid COMMITTED; `now < OpeningAt`; `amount` in `(0, MaxAmount]` and `>= BidSecurityAmount`; `validUntil` in `(now, now+10y]` and `>= ClosingAt+120d` |
| R5 | `WithdrawBid(tenderID)` | the bidder | bid COMMITTED; PUBLISHED and `now < ClosingAt` |
| R6 | `CloseTender(tenderID)` | anyone | PUBLISHED; `now >= ClosingAt+SkewGrace`; stores SEAL; 0 bids: FAILED + NO_BIDS; 1 bid: SINGLE_BID; `< MinBidders`: BELOW_MIN_BIDDERS (tender still CLOSED) |
| R7 | `ApproveOpening(tenderID)` | TOC_MEMBER of PEMSP, BPPA, CAG, ACC or BCC | CLOSED; `now >= OpeningAt+SkewGrace`; distinct member IDs; at most one approval from the PE MSP; OPENED once approvals come from >= 3 distinct MSPs and one of them is BPPA or CAG (`openingMSPs`) |
| R8 | `RevealBid(tenderID, bidderID, price, salt) -> status` | that bidder or any TOC_MEMBER | OPENED; `now < OpeningAt+RevealWindow` (afterwards unrevealed bids are only marked by R9); bid COMMITTED; match: REVEALED; mismatch by the bidder itself: INVALID + COMMITMENT_MISMATCH and **no error** (an error would roll the flag back); mismatch by a TOC_MEMBER: error, bid untouched |
| R9 | `FinalizeEvaluation(tenderID, officialEstimate, estimateSalt, nonResponsive[], milestoneAmounts[])` | TEC_CHAIR (PEMSP) | OPENED; estimate commitment must open (else error); `milestoneAmounts` is the payment schedule (required only when there is a winner: 1-50 amounts, each in `(0, MaxAmount]`, summing to the winning price), stored on the AWARD key; unrevealed bids need `now >= OpeningAt+RevealWindow+SkewGrace`, then INVALID + NOT_REVEALED; candidates REVEALED, SecurityVerified, not listed, not debarred (DEBARRED_EXCLUDED); none: AWARD status FAILED + NO_RESPONSIVE_BID; winner = lowest price, then earliest SubmittedAt, then bidderID; flags ABNORMALLY_LOW, ABOVE_ESTIMATE, PRICE_CLUSTER; writes the AWARD key (status EVALUATED), never TENDER |
| R10 | `ApproveAward(tenderID)` | HOPE (PEMSP) | EVALUATED; writes AWARD: AWARD_PROPOSED, `StandstillEndsAt = now+7d` |
| R11 | `FileComplaint(tenderID, complaintID, groundsHash)` | BIDDER with a bid on the tender | AWARD_PROPOSED or UNDER_REVIEW; `now < StandstillEndsAt`; writes only the new COMPLAINT key (policy BPPAMSP AND CAGMSP); UNDER_REVIEW and OpenComplaints are derived from the OPEN complaints, so the PE's peer is not needed |
| R12 | `ResolveComplaint(tenderID, complaintID, decision, decisionHash)` | REVIEW_PANEL (BPPAMSP) | complaint OPEN; DISMISSED: writes the COMPLAINT key only (tender returns to AWARD_PROPOSED, same standstill end, once no complaint is OPEN); UPHELD: other OPEN complaints MOOT; writes COMPLAINT keys only. The reverted award is derived (see record split), so the PE's peer is not needed |
| R13 | `FinalizeAward(tenderID)` | anyone | AWARD_PROPOSED (so no OPEN complaint); `now >= StandstillEndsAt+SkewGrace`; writes AWARD: AWARDED |
| R14 | `RecordPerformanceSecurity(tenderID, ref, amount)` | ORACLE_BANK (BankOracleMSP) | AWARDED; `now <= AwardedAt+28d`: writes AWARD: CONTRACTED, later: error |
| R14b | `FlagAwardLapsed(tenderID)` | anyone | AWARDED and `now > AwardedAt+28d+SkewGrace`: flag AWARD_LAPSED; idempotent (a second call is a no-op without event) |
| R15 | `ApproveMilestone(tenderID, n, evidenceHash)` | ENGINEER of PEMSP and MONITOR of CivilMSP (PE_OFFICIAL no longer approves) | CONTRACTED; `1 <= n <= len(schedule)`; each role approves once; both roles (two distinct MSPs): APPROVED, event PaymentRequested |
| R16 | `RecordPayment(tenderID, n, paymentRef)` | ORACLE_IBAS (FinanceMSP) | tender CONTRACTED; `n` within the schedule; milestone APPROVED: PAID and the scheduled `amount` is stored on the milestone; `now > ApprovedAt+30d`: flag LATE_PAYMENT |
| R17 | `DebarBidder(bidderID, until, orderRef)` | REGISTRAR (BPPAMSP) | `until` in `(now, now+10y]` (and later than the current end if still debarred); status DEBARRED |
| R18 | `ExpireTender(tenderID)` | anyone | PUBLISHED, CLOSED or OPENED and `now >= max(OpeningAt, last complaint decision)+30d+SkewGrace` (an UPHELD decision restarts the clock for the re-evaluation): writes an `EXPIRY` record (not TENDER or AWARD, so no PE endorsement is needed) and flag TENDER_EXPIRED; `GetTender` then reports FAILED |
| R19 | `FlagComplaintOverdue(tenderID, complaintID)` | anyone | complaint OPEN and `now >= FiledAt+14d+SkewGrace`: flag COMPLAINT_OVERDUE (escalation only, never a decision); idempotent |
| Q | `GetTender`, `GetBid`, `ListBids`, `ListFlags`, `ListComplaints`, `GetMilestone`, `GetSeal`, `GetInclusionProof(tenderID, commitment)`, `VerifyInclusion(tenderID, commitment, proofJSON) -> bool` | anyone | read-only; `VerifyInclusion` checks against the stored seal root. While a tender is PUBLISHED or CLOSED (or was expired before opening), `GetBid` is limited to the bidder itself, BPPA TOC members, the BPPA review panel, the bank oracle and CAG/ACC/BCC identities (no role of the PE's MSP), and `ListBids` returns everyone else one redacted entry per bid (commitment and status; no bidder, package CID or security data), i.e. counts only. From OPENED on both are open. `GetInclusionProof` returns only a commitment proof (no bidder identity), so it stays open |

Statuses: tender PUBLISHED, CLOSED, OPENED, EVALUATED, AWARD_PROPOSED, UNDER_REVIEW, AWARDED, CONTRACTED, FAILED;
bid COMMITTED, WITHDRAWN, REVEALED, INVALID; bidder ACTIVE, DEBARRED.

Events: BidderRegistered, BidderCertUpdated, TenderPublished, OpeningKeyRegistered, TenderAmended, BidCommitted, BidSecurityRecorded, BidWithdrawn,
TenderSealed, OpeningApproved, BidRevealed, EvaluationFinalized, NotificationOfIntention, ComplaintFiled,
ComplaintResolved, NOAIssued, BidderDebarred, PerformanceSecurityRecorded, AwardLapsed,
MilestoneApprovalRecorded, PaymentRequested, PaymentRecorded, ProcuringEntityRegistered, ProcuringEntityRevoked,
TenderExpired, ComplaintOverdue.

Flags: LATE_AMENDMENT, NO_BIDS, SINGLE_BID, BELOW_MIN_BIDDERS, COMMITMENT_MISMATCH, NOT_REVEALED,
DEBARRED_EXCLUDED, NO_RESPONSIVE_BID, ABNORMALLY_LOW, ABOVE_ESTIMATE, PRICE_CLUSTER, AWARD_LAPSED, LATE_PAYMENT, TENDER_EXPIRED, COMPLAINT_OVERDUE.

## Key-level endorsement policies

Set with the shim's state-based endorsement API (the award policy as a hand-built `SignaturePolicyEnvelope`,
because `statebased` can only AND orgs); all principals are `peer` role. The tests decode the stored envelope and check
which sets of signing organisations satisfy it. They use a small hand evaluator with the semantics of Fabric's
`cauthdsl`; the real evaluator is in the full `hyperledger/fabric` module and would add hundreds of dependencies, so it
is not imported.

| Key | Created by | Policy |
|---|---|---|
| `TENDER(tenderID)` | `PublishTender` (R1) | PEMSP AND BPPAMSP AND CAGMSP |
| `BIDDER(bidderID)` | `RegisterBidder` (R0) | BPPAMSP AND CAGMSP (from the second write on: `DebarBidder`, `UpdateBidderCert`) |
| `PROCURINGENTITY(mspID)` | `RegisterProcuringEntity` (R0b) | BPPAMSP AND CAGMSP (from the second write on) |
| `AWARD(tenderID)` | `PublishTender` (R1), as an empty placeholder, policy set in the same transaction | PEMSP AND BPPAMSP AND (CAGMSP OR ACCMSP), i.e. 3-of-3 over [PE, BPPA, 1-of-2(CAG, ACC)] |
| `COMPLAINT(tenderID,complaintID)` | `FileComplaint` (R11) | BPPAMSP AND CAGMSP (also governs `ResolveComplaint`) |
| `OPENINGKEY(tenderID)` | `RegisterOpeningKey` (R1b) | BPPAMSP AND CAGMSP (created under the chaincode-level policy BPPA AND BCC) |

`PublishTender` rejects a caller whose MSP is not an active allow-list entry, and any reserved MSP (BPPA, CAG, ACC, BCC,
Civil, Bank, Finance): the PE must be a separate org, otherwise the principals of the policies collapse.

Record split. `TENDER` holds the pre-award life cycle (publication, amendments, close, opening). `AWARD` holds all
award-stage state: status (EVALUATED, AWARD_PROPOSED, AWARDED, CONTRACTED, or FAILED after a failed evaluation),
winner, winning price, official estimate, non-responsive list, the milestone schedule (`milestones`), `StandstillEndsAt`, `AwardedAt`, `ContractedAt`,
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
  peers. `ExpireTender` and `FlagComplaintOverdue` write no PE-protected key either.
* PE-stallable steps (liveness): the PE's peers can stall by withholding endorsement every call that writes TENDER or AWARD:
  `CloseTender` and `ApproveOpening` (TENDER), `FinalizeEvaluation`, `ApproveAward`, `FinalizeAward` and
  `RecordPerformanceSecurity` (AWARD), and `AmendTender`. The remedies are `ExpireTender` (a stuck PUBLISHED, CLOSED or OPENED
  tender fails 30 d after openingAt), `FlagAwardLapsed` and the oversight flags; a stalled AWARDED or AWARD_PROPOSED tender stays
  visible but is not failed automatically.
* Residual trust boundaries: evaluation inputs (BID, SEAL, bid security from R4, reveals) are written under the chaincode-level
  policy BPPA AND BCC, not the award policy. The transaction timestamp is client-supplied and only bounded by the endorsers'
  clocks. State-advancing calls (R6, R7, the R9 reveal window, R13, R14b, R18, R19) therefore wait `SkewGrace` (15 min; 2 s in
  the demo build) past the deadline, while bidder actions keep their strict `ts < deadline`. Client-supplied times are bounded to
  `now+10y` and amounts to `MaxAmount`. Bidders are accepted only from BPPAMSP; PE_OFFICIAL is bound to the tender's PEMSP after
  publication. TOC members (`ApproveOpening`, and the `RevealBid` TOC path) must belong to the tender's PEMSP, BPPAMSP, CAGMSP, ACCMSP or BCCMSP.
* R14 now needs the AWARD policy rather than BPPA AND BCC as report section 5.4 lists for oracle facts.

### Endorsement matrix

Whose peers must endorse, per function. A transaction must satisfy the policy of every key it writes; keys without a
key-level policy (new keys, BID, BIDDER, FLAG, SEAL, MILESTONE) fall under the chaincode-level policy BPPA AND BCC.

| Function | Keys written | Orgs whose peers must endorse |
|---|---|---|
| `RegisterBidder` | BIDDER (new) | BPPA, BCC |
| `DebarBidder`, `UpdateBidderCert` | BIDDER | BPPA, CAG |
| `RegisterProcuringEntity`, `RevokeProcuringEntity` | PROCURINGENTITY | BPPA, BCC (first write); BPPA, CAG afterwards |
| `PublishTender` | TENDER, AWARD (both new) | BPPA, BCC |
| `RegisterOpeningKey` | OPENINGKEY (new) | BPPA, BCC (any later write needs BPPA, CAG) |
| `AmendTender` | TENDER, BID (security reset), FLAG | PE, BPPA, CAG, BCC |
| `SubmitBid`, `RecordBidSecurity`, `WithdrawBid`, `RevealBid` | BID (SubmitBid also BIDCOMMIT, RevealBid also FLAG) | BPPA, BCC |
| `CloseTender` | TENDER, SEAL, FLAG | PE, BPPA, CAG, BCC |
| `ApproveOpening` | TENDER | PE, BPPA, CAG |
| `ExpireTender`, `FlagComplaintOverdue` | EXPIRY (new), FLAG | BPPA, BCC |
| `FinalizeEvaluation` (R9), including the failed-evaluation branch | BID and FLAG when it invalidates or flags, AWARD (also written when no bid is responsive) | PE, BPPA, (CAG or ACC), and BCC when BID or FLAG is written |
| `ApproveAward` (R10), `FinalizeAward` (R13), `RecordPerformanceSecurity` (R14) | AWARD | PE, BPPA, (CAG or ACC) |
| `FileComplaint` (R11) | COMPLAINT (new) | BPPA, BCC |
| `ResolveComplaint` (R12), DISMISSED or UPHELD | COMPLAINT | BPPA, CAG |
| `FlagAwardLapsed`, `ApproveMilestone`, `RecordPayment` | FLAG, MILESTONE | BPPA, BCC |

PE means the peers of the tender's own `PEMSP`.

## State

Composite keys with JSON values (each has a `docType` field): `TENDER(tenderID)`, `AWARD(tenderID)`, `BIDDER(bidderID)`,
`BID(tenderID,bidderID)`, `OPENINGKEY(tenderID)`, `SEAL(tenderID)`, `COMPLAINT(tenderID,complaintID)`,
`FLAG(tenderID,code,subject)`, `MILESTONE(tenderID,n)` (n zero-padded to 10 digits), `PROCURINGENTITY(mspID)`, `EXPIRY(tenderID)`,
`BIDCOMMIT(tenderID,commitment)` (owner bidderID; written by SubmitBid, the previous commitment of a replaced bid is deleted).
Every stored record carries `"schemaVersion":1`; reading a record with a higher version fails (a record without the field reads as 1).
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
| OpeningQuorum | 3 distinct MSPs (at most one PE, one of BPPA/CAG) |
| RevealWindow | 3 d (after OpeningAt; 180 s in the demo build) |
| SkewGrace | 15 min past a deadline for state-advancing calls (2 s in the demo build) |
| TenderExpiry | 30 d after OpeningAt (`ExpireTender`) |
| ComplaintDeadline | 14 d after filing (`FlagComplaintOverdue`) |
| MaxHorizon | 10 years: bound for client-supplied times |
| MaxMilestones | 50 |
| StandstillPeriod | 7 d |
| AbnormallyLowPct | 20 (price < estimate x 80%) |
| AboveEstimatePct | 10 (price > estimate x 110%) |
| PriceClusterPct | 1 (>= 3 candidates and (max-min) x 100 < min x 1) |
| BidSecurityMinValidity | 120 d after ClosingAt |
| PerformanceSecurityDeadline | 28 d after award |
| PaymentDeadline | 30 d after milestone approval |
| MilestoneApprovals | 2: ENGINEER (PEMSP) and MONITOR (CivilMSP) |
| MaxAmount | 10^15 BDT (overflow guard, added) |

## Limitations

* Deployed and exercised on a live 7-orderer BFT network (`network.sh deploy demo`, `network.sh smoke`, `scripts/demo.sh`); the peers enforce the TENDER and AWARD key-level policies (smoke: `ENDORSEMENT_POLICY_FAILURE` without PE or BPPA, or without CAG/ACC on AWARD).
* Threshold decryption of bids is off-chain; `ApproveOpening` only records the k-of-n committee approval.
* Conflict-of-interest checks are off-chain; the chaincode does not know who is related to whom.
* Oracle (bank, IBAS) data is trusted through the oracle's MSP identity and role; no guarantee document or signature is verified on-chain.
* Flags are an append-style audit signal; after an upheld complaint and re-evaluation, flags from the earlier evaluation remain and are not cleared.
* `SubmittedAt` is the time of the latest (re)submission, so replacing a bid moves its tie-break position.
* A bid withdrawn and re-submitted starts with no bid security on record.
* The transaction timestamp is client-supplied; `SkewGrace` and the 10-year bound limit what skew can do, but the endorsers' own clock-skew checks remain the primary guard.
* `certFingerprint` is compared to the caller's certificate, so a bidder whose certificate is re-enrolled cannot act until a REGISTRAR calls `UpdateBidderCert`; the registrar is trusted to verify the new certificate off-chain (the history keeps the audit trail).
* Residual D2 leak: `GetBid`/`ListBids` confidentiality is a chaincode-level read filter only. The PE's own peer stores the raw read/write sets (BID keys contain the bidderID) and its operators can read bidder identities from their own ledger copy. Only private data collections or pseudonymous bid handles (the rejected D2 alternative) close that. The events `BidCommitted`, `BidSecurityRecorded` and `BidWithdrawn` carry only tenderID and commitment, no bidderID; consumers that need the bidder (the bank oracle) call `GetBid` with an allowed identity.
* `GetBid`/`ListBids` confidentiality is a chaincode-level read filter: the data is still in the channel ledger and in blocks, which the channel ACLs (network side) must protect.
* Revoking a procuring entity does not stop its already-published tenders. Records written before this version have no `openingMSPs` or `milestones` (no migration; there is no live data).
* The milestone schedule is fixed per evaluation round by the TEC chair; there is no amendment function.
* Role-only checks for PE_OFFICIAL, TOC_MEMBER, BIDDER, ENGINEER and MONITOR trust the issuing organisation's CA.
* An upheld complaint re-opens evaluation without automatically excluding the previous winner; the TEC chair must do that via `nonResponsive`.
* Query functions are open to any channel member; revealed prices are therefore public to the channel.
