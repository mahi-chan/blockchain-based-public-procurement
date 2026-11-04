# Blockchain Data Structure

## Block header structure

ProcureChain-BD uses Fabric's native block format {fabric}. Each block has three parts:

| Part | Field | Type / size | Content |
|---|---|---|---|
| Header | `number` | uint64 | Block height, starting at 0 (genesis/config block) |
| Header | `previous_hash` | 32 bytes | SHA-256 of the previous block's header |
| Header | `data_hash` | 32 bytes | SHA-256 over the block's transaction envelopes |
| Data | `data[]` | list of bytes | Serialised transaction envelopes |
| Metadata | `SIGNATURES` | list | Signatures of ≥ 5 SmartBFT consenters over the header (plus last-config index) |
| Metadata | `TRANSACTIONS_FILTER` | byte array | Validation code per transaction (valid, MVCC conflict, endorsement failure, ...) |
| Metadata | `COMMIT_HASH` | 32 bytes | Peer-computed hash over the state updates of this block |

The header hash is computed over an ASN.1 DER encoding of (`number`, `previous_hash`, `data_hash`). Fabric's header has no timestamp field; time comes from each transaction's signed channel header, which the chaincode reads with `GetTxTimestamp()`.

## Transaction format

| Layer | Fields |
|---|---|
| Envelope | `payload`, `signature` (client's ECDSA signature over payload) |
| Channel header | `type` = ENDORSER_TRANSACTION, `channel_id`, `tx_id` = SHA-256(nonce ∥ creator), `timestamp`, `epoch`, chaincode name |
| Signature header | `creator` (MSP ID + X.509 certificate with role attribute), `nonce` (anti-replay) |
| Proposal payload | Chaincode function name and arguments |
| Proposal response | Read-write set, chaincode event, response status |
| Endorsements | List of (endorser certificate, signature) from the peers the policy requires |

Example application-level content of a bid transaction (price is absent):

```
fn:   SubmitBid
args: tenderID = "LGED-2026-0417", commitment = "9f2c…e1", packageCID = "bafy…q4"
creator: BPPAMSP / cert(role=BIDDER, bidderId=BD-88213)
reads:  BIDDER~BD-88213 (v12), TENDER~LGED-2026-0417 (v3)
writes: BID~LGED-2026-0417~BD-88213 = {status: COMMITTED, submittedAt: 1793810400, ...}
endorsements: BPPA.peer0, BCC.peer1
```

## World state (ledger) schema

The world state is a CouchDB key-value store of JSON documents. Keys are Fabric composite keys, so all bids for a tender can be read with one prefix query.

| Key | Main fields |
|---|---|
| `TENDER~tenderID` | peMSP, title, method (OTM/LTM/RFQ), docHash, estimateCommitment, bidSecurityAmount, minBidders, publishedAt, closingAt, openingAt, status, version, amendments[], openingApprovals[], winner, winningPrice, standstillEndsAt, openComplaints |
| `BIDDER~bidderID` | regNoHash, certFingerprint, status (ACTIVE / DEBARRED), debarredUntil |
| `BID~tenderID~bidderID` | commitment, packageCID, submittedAt, status (COMMITTED / WITHDRAWN / REVEALED / INVALID), securityVerified, securityRef, price (after reveal) |
| `SEAL~tenderID` | Merkle root, sorted leaf commitments, count, sealedAt |
| `COMPLAINT~tenderID~complaintID` | bidderID, groundsHash, status (OPEN / UPHELD / DISMISSED / MOOT), decisionHash |
| `MILESTONE~tenderID~n` | evidenceHash, approvals by role, approvedAt, paymentRef, status |
| `FLAG~tenderID~code~subject` | code (e.g. SINGLE_BID, PRICE_CLUSTER), detail, raisedAt |

**Hiding who has bid.** A plain `BID~tenderID~bidderID` key would show PE and observer peers which firms have bid before the deadline, which invites the intimidation of rivals that TIB describes {tib2025}. In production the bid key therefore uses a pseudonym H(bidderID ∥ salt), and the pseudonym-to-bidder mapping sits in a BPPA/BCC private data collection until the tender is sealed (R6). The prototype uses plain IDs for readability.

Personal KYC data (NID numbers, ownership details) is kept in a private data collection shared only by BPPA and the registry oracle; the public ledger stores only its salted hash. CouchDB indexes on (docType, status) and (docType, peMSP) support dashboards and audits.

## Merkle tree usage

Fabric's `data_hash` is a flat hash over the block's transactions, and Fabric keeps no Merkle root over the world state (unlike Ethereum's Merkle-Patricia trie). ProcureChain-BD therefore adds Merkle trees {merkle} where proofs are useful:

1. **Bid-box seal.** When a tender closes, the chaincode builds a Merkle tree over the sorted bid commitments and stores the root (Figure 5). Leaves are hashed as SHA-256(0x00 ∥ C) and internal nodes as SHA-256(0x01 ∥ left ∥ right), which prevents a leaf from being passed off as an internal node. Any bidder can obtain an inclusion proof (for bid C in the figure, the siblings H3 and H01) and check that their bid was counted. This settles "your bid never arrived" disputes, and no bid can be added after the seal.
2. **Tender document package.** Each file of the tender document is a leaf; the root is the `docHash`. A bidder can verify one drawing without downloading the whole package, and an amendment shows exactly which files changed.
3. **Daily public anchoring.** Once a day the hashes of that day's blocks form a Merkle tree whose root is timestamped on Bitcoin through OpenTimestamps {ots}, which aggregates many roots into one Bitcoin transaction at no cost to the user. Anyone can later prove that the ledger existed in that form on that date, even if all consortium members colluded to rewrite it.

![Figure 5. Merkle bid-box seal; highlighted nodes form the inclusion proof for bid C](diagrams/fig6-merkle-seal.png){width=4.8in}
