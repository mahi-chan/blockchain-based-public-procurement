---
title: "ProcureChain-BD: A Consortium Blockchain for Transparent Public Procurement in Bangladesh"
subtitle: "Real-world Blockchain Application Design (Topic 15: Public Procurement Transparency)"
author: "[Your Name] · MSc Student ID: [Student ID] · Computer Science and Engineering Discipline, Khulna University"
date: "Submitted to: [Course Teacher] · 5 November 2026"
abstract: |
  Public procurement absorbs most of Bangladesh's development budget, yet collusion, insider leakage and opaque evaluation persist despite the national e-GP portal. This report designs ProcureChain-BD, a Hyperledger Fabric v3 consortium blockchain that serves as an integrity layer beneath e-GP. Phases 1-8 of blockchain application design are followed: problem definition, requirements, design decisions, cryptography, peer-to-peer network, SmartBFT consensus, data structures and smart contract design. Key mechanisms are commit-reveal sealed bids with 3-of-5 threshold opening, a Merkle-sealed bid box, multi-agency endorsement policies, and eighteen IF-THEN-WHEN contract rules with oracles and failure modes. The rules are implemented as compiled and unit-tested Go chaincode.
---


# Problem Definition

## The real-world problem

Public procurement is the largest channel of government spending in Bangladesh. According to the Bangladesh Public Procurement Authority (BPPA), about 85% of the Annual Development Programme and about 45% of the national budget, roughly USD 30 billion a year, is spent through procurement [1]. Procurement is governed by the Public Procurement Act 2006 as amended in 2025 and the new Public Procurement Rules 2025, which replaced the 2008 Rules on 28 September 2025 [2, 3]. Since 1 July 2026 every tender must go through the national electronic Government Procurement (e-GP) portal operated by BPPA [4]. By late 2025 the portal had handled more than one million tenders from about 14,000 procuring entities and 143,000 registered tenderers [5].

Digitisation has not removed corruption. Bangladesh scored 24 out of 100 on Transparency International's 2025 Corruption Perceptions Index, ranking 150th of 182 countries [6]. Transparency International Bangladesh (TIB) found that in the ten highest-spending ministries the top 5% of contractors won 61% of total e-GP contract value [7, 8]. The same study concluded that e-GP had not significantly reduced political influence or collusive bidding through syndicates [7], and an earlier TIB analysis found that one contract in five received a single bid [9]. Earlier TIB work reported local power-holders deciding who may submit tenders [10].

## Limitations of the current system

1. **A single operator controls the record.** e-GP is a centralised database. Its logs, timestamps and documents are held and administered by one authority, so an insider with database access could alter a record or a timestamp, and outsiders have no independent way to detect it.
2. **Sealed bids rely on trust.** Confidentiality before opening depends on access controls. An administrator or colluding official who reads bids early can pass prices to a favoured firm.
3. **Evaluation discretion is opaque.** Committees can declare competitors non-responsive. The reasons are not visible to the public, and responsibility for each decision is hard to trace.
4. **Estimates and amendments can be gamed.** Late addenda, short bidding windows and estimates adjusted after bids are seen all favour insiders. Until 2025 the rules also capped bid prices within ±10% of the official estimate (5% for limited tendering), which made the estimate itself valuable inside information [11].
5. **Weak follow-through after award.** Variation orders, inspection reports and payments sit in separate systems, so work certified but not done, and delayed payments, are hard to trace.
6. **Limited public verifiability.** Citizens and journalists can read what the portal publishes, but they cannot prove that a published record is complete or unchanged.

## Why blockchain is suitable

The core need is a shared record that several mutually distrusting parties write to, with no party trusted to keep it honestly alone. The parties are procuring entities, BPPA, auditors, the anti-corruption agency, banks, bidders and the public. This is the situation in which a permissioned blockchain is justified rather than an ordinary database [12]. Blockchain adds four properties the current system lacks:

- **Tamper evidence** across many independent organisations;
- **procurement rules executed as code** for deadlines, bid opening, award and complaints;
- **separation of duties** enforced by multi-agency signatures;
- **verifiable transparency** through hashes, Merkle proofs and public anchoring.

An international proof of concept for Colombia, by the World Economic Forum with the Inter-American Development Bank, suggested that blockchain could make procurement more transparent. It also found weaknesses in fully permissionless networks [13], and Bangladesh's own National Blockchain Strategy lists public procurement as a candidate use case [14]. ProcureChain-BD therefore keeps the e-GP user experience and adds a consortium blockchain as its integrity layer.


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


# Design Decisions

ProcureChain-BD is designed as an integrity layer beneath the existing e-GP portal. Officials and bidders keep using familiar screens; the portal back end submits transactions to the blockchain, and every state change that matters for accountability is recorded there. Figure 1 shows the overall architecture.

![Figure 1. System architecture of ProcureChain-BD](diagrams/fig1-architecture.png){width=5.2in}

## Blockchain type: consortium (permissioned)

| Criterion | Public (e.g., Ethereum mainnet) | Private (single owner) | **Consortium (chosen)** |
|---|---|---|---|
| Who writes / validates | Anyone | One agency | Named statutory bodies |
| Bid confidentiality | Everything public | Owner sees all | Hashes on-chain, data shared by policy |
| Trust model fits problem | No accountability of validators | Same single point of control as today | No single agency can rewrite history |
| Cost and legality | Gas fees in cryptocurrency | Low | Low, no token needed |
| Throughput / finality | Low, probabilistic or delayed | High | High, deterministic |

A public chain fails on three counts: tender and bidder data are commercially sensitive, every transaction would need a cryptocurrency fee, and Bangladesh Bank has repeatedly warned that virtual currency transactions are not authorised [15]. A private chain run by BPPA alone would reproduce today's problem, because the operator could still rewrite its own log. The consortium model places validation power with several bodies that check one another: BPPA, the Finance Division, the Comptroller and Auditor General (CAG), the Anti-Corruption Commission (ACC), Bangladesh Bank, Bangladesh Computer Council (BCC) and an independent civil-society or academic node. This matches the "multiple mutually distrusting writers, no always-online trusted third party" case where a permissioned blockchain is justified [12]. Public transparency is restored separately through a read-only portal and public anchoring (Section 7.4).

## Consensus: Byzantine fault tolerant ordering (SmartBFT)

The threat in procurement is not only crashed servers but dishonest insiders who may run a node. A crash-fault-tolerant protocol such as Raft assumes every node is honest, so a captured leader could reorder or censor bids. Proof of Work wastes energy and gives only probabilistic finality, and Proof of Stake requires a tradable token. We therefore choose a PBFT-family protocol [16]: the SmartBFT ordering service of Hyperledger Fabric v3 [17, 18]. It tolerates f Byzantine orderers out of n = 3f + 1 and gives immediate, irreversible finality, which matters legally: a published award cannot be undone by a chain reorganisation. Section 6 details the protocol.

## Platform: Hyperledger Fabric v3

| Need | Fabric v3 | Hyperledger Besu (QBFT) | R3 Corda |
|---|---|---|---|
| Multi-agency approval per transaction | Endorsement policies, incl. key-level | Contract logic only | Notary + signatures |
| Confidential data among subsets | Private data collections, channels | Limited (private transactions) | Point-to-point by design |
| BFT ordering | SmartBFT (native in v3) | QBFT | BFT notary (optional) |
| Rich world-state queries | CouchDB JSON queries | Key-value only | SQL vault |
| Language, token | Go/Java/JS; no token | Solidity; Ether exists | Kotlin/Java; no token |

Fabric is chosen because its execute-order-validate architecture [19] lets us state, as policy, *which* organisations must sign each kind of transaction. This turns the legal principle of separation of duties into a cryptographic rule. Chaincode is written in Go.

## On-chain versus off-chain storage

| Data | Location | Reason |
|---|---|---|
| Tender metadata, deadlines, status, version history | On-chain (world state) | Must be tamper-evident and enforce rules |
| Tender documents, BOQ, drawings | Off-chain private IPFS cluster; SHA-256 hash and CID on-chain | Large files; hash proves integrity |
| Official cost estimate | Commitment (hash) on-chain at publication, value revealed at evaluation | Cannot be changed after bids are seen |
| Bid price before opening | Never stored in clear; only commitment C on-chain | Prevents leakage |
| Encrypted bid package | Off-chain IPFS, CID on-chain | Confidential until threshold opening |
| Bidder KYC (NID, TIN, ownership) | Private data collection (BPPA and registry oracle only); salted hash on-chain | Personal data protection |
| Evaluation results, award, complaints, payments | On-chain | Core accountability record |

IPFS addresses content by its hash [20], so a document fetched from any node can be checked against the CID recorded on the ledger. Figure 2 traces how data moves between the two layers through the tender lifecycle.

![Figure 2. Data flow between off-chain storage, oracles and the ledger](diagrams/fig2-data-flow.png){width=3.0in}


# Cryptographic Foundation

## Hash function: SHA-256

SHA-256 [21] is used throughout because it is Fabric's default, is standardised by NIST, and has 128-bit collision resistance. Its uses are:

| Use | Input | Purpose |
|---|---|---|
| Block chaining | Previous block header | Any edit to an old block breaks every later link |
| Block data hash | Transactions in the block | Binds header to contents |
| Document fingerprint | Tender documents, inspection photos, decisions | Proves a file is the one approved |
| Bid commitment | "PCBD-BID-v1" ∥ tenderID ∥ bidderID ∥ price ∥ salt | Hiding and binding sealed bid |
| Estimate commitment | "PCBD-EST-v1" ∥ tenderID ∥ estimate ∥ salt | Locks the official estimate |
| Merkle trees | Bid commitments, document parts, daily block hashes | Compact inclusion proofs |
| IPFS CID | File contents | Content addressing |

The commitment is *binding* because SHA-256 is collision resistant: since the bidder chooses both openings, changing the price later would require finding a collision, which is infeasible, and *hiding* because the 256-bit random salt prevents anyone from guessing the price by trying candidate values. Fields are joined with a separator that is forbidden inside identifiers and the price is a decimal integer, so the encoding is unambiguous. The version tag gives domain separation, so a bid commitment can never be confused with an estimate commitment or a Merkle node.

## Digital signature algorithm: ECDSA P-256

Every transaction proposal, endorsement, block and consensus message is signed with ECDSA over NIST curve P-256 with SHA-256 [22], the Fabric default. Fabric normalises signatures to the "low-S" form so that a valid signature cannot be altered into a second valid one. A SmartBFT block carries signatures from a quorum of orderers, so a peer can verify that the block was agreed and not forged by one node. Because each signer holds a certificate bound to a named official or firm, signatures provide **non-repudiation**: an official who approves an award cannot later deny it. Bangladesh law recognises digital signatures issued under the licensed certifying-authority regime, and the 2022 amendment to the Evidence Act makes digital records and signatures admissible in court [23].

## Key management strategy

| Key | Holder and storage | Lifetime and control |
|---|---|---|
| Consortium root of trust | CCA Bangladesh–licensed CA, offline | Multi-person key ceremony, split backup |
| Organisation root CA (one per org) | Offline HSM | 5-10 years; used only to sign intermediates |
| Intermediate Fabric CA | Online HSM (PKCS#11) | 2-3 years; issues enrolment and TLS certificates |
| Peer / orderer signing and TLS keys | HSM in data centre | 1 year, automated renewal |
| Officials (PE, TEC, TOC, HOPE) | FIPS 140-2 smart-card token with PIN | 1-2 years; role carried as certificate attribute |
| Bidders | Hardware token or phone secure enclave | 1-2 years; revoked on debarment or compromise |
| Tender opening key | Split 3-of-5 among TOC members | One tender only |

Certificates carry a `role` attribute (for example `PE_OFFICIAL`, `TEC_CHAIR`, `BIDDER`) that chaincode checks before any action. Keys are generated inside the token or HSM and never exported. Compromised or departing users are revoked through certificate revocation lists added to the channel's MSP configuration. The lifecycle (generation, distribution, rotation, revocation, destruction) follows NIST SP 800-57 [24].

## Bid confidentiality and threshold opening

Each bid package is encrypted with a fresh AES-256-GCM key, and that key is encrypted to the tender's public opening key. The matching private key is never held by one person: five share-holders run a distributed key generation [25] so that any three can decrypt and two cannot. One share belongs to a Tender Opening Committee (TOC) member of the procuring entity and one each to TOC members of BPPA, CAG, ACC and BCC, so the procuring entity plus any one ally holds two shares and cannot reach the threshold. (Plain Shamir secret sharing [26] would need a trusted dealer who briefly knows the whole key, so it is only a fallback.) Shares are combined only after the chaincode has recorded opening approvals from three organisations (at most one from the procuring entity) and moved the tender to OPENED (rule R7). Leaking bids early therefore needs collusion across organisations, and every approval is recorded on-chain. All node-to-node and client connections use mutually authenticated TLS 1.3. The full message sequence appears in Figure 7 (Section 8).


# P2P Network Design

## Node types and roles

| Node type | Operated by | Role |
|---|---|---|
| Orderer (7) | BPPA, Finance Division, CAG, ACC, Bangladesh Bank, BCC, civil-society/academic body | SmartBFT consenters: order transactions into blocks and sign them |
| Endorsing peer (2 per org) | BPPA, BCC, CAG, ACC, PE organisations (LGED, RHD, PWD, ...) | Execute chaincode, sign endorsements, hold ledger and world state |
| Committing peer | PE regional offices | Validate and store blocks; serve local queries |
| Anchor peer (1 per org) | Each organisation | Advertises the org to others for cross-org gossip |
| Observer peer | Civil-society node | Read-only; feeds the public OCDS portal, excludes private data |
| Fabric CA | Each organisation | Issues enrolment and TLS certificates with role attributes |
| State database | Beside each peer | CouchDB holding the JSON world state |
| IPFS cluster node (≥3) | BPPA, BCC, CAG | Stores documents and encrypted bids, replication factor 3 |
| Oracle adapter | Bangladesh Bank (banks), Election Commission, RJSC, NBR, Finance Division | Sign external facts; the signed attestation is submitted as a transaction and verified by chaincode |
| Client / gateway | e-GP back end, bidder app, audit console | Build proposals and submit through the Fabric Gateway |

Procuring entities run peers but **not** orderers: they are the parties whose decisions are being checked, so ordering power sits with oversight bodies. The running demonstration is a single-host scale-down (see `README.md`).

## Network topology

The topology is hybrid (Figure 3). The seven orderers form a fully connected mesh, because BFT protocols exchange all-to-all messages. Peers form a partially connected gossip mesh: peers inside an organisation connect to each other, and organisations connect through anchor peers. Orderer and peer nodes are spread across the national data centre and a disaster-recovery site so that losing one building does not stop the network.

![Figure 3. Network topology: BFT ordering cluster (logically a full mesh, drawn as a ring), peer gossip and clients](diagrams/fig4-network-topology.png){width=5.9in}

## Communication protocols

| Link | Protocol |
|---|---|
| Client → peers / orderers | gRPC over HTTP/2 with mutual TLS 1.3, via the Fabric Gateway API |
| Orderer ↔ orderer | SmartBFT messages (pre-prepare, prepare, commit, view change) over authenticated gRPC streams |
| Orderer → peers | Deliver service: signed blocks pulled by each organisation's leader peer |
| Peer ↔ peer | Gossip: push-pull block dissemination, anti-entropy state reconciliation, private-data distribution to authorised peers only |
| Off-chain storage | libp2p (bitswap) inside a private IPFS swarm protected by a shared swarm key |
| Oracles → chain | HTTPS REST; attestations signed as JWS and then submitted as signed Fabric transactions |
| Public portal | HTTPS REST serving OCDS-format JSON [27] |

## Validator and participant selection

Membership is permissioned by law, not won by stake or computing power. The seven ordering organisations are named in the governing regulation, and each must run its node to an agreed service level. Fabric's default MAJORITY policies would let the many PE organisations out-vote the oversight bodies, so channel-configuration and chaincode-lifecycle policies are set explicitly to BPPA AND CAG AND ACC AND a majority of all organisations. Changes to the consenter set require at least five of the seven orderer organisations, so a minority cannot pack the validator set. Bidders join after KYC through the bidder registry (rule R0), and officials receive role certificates from their organisation's CA.

Endorsement policies decide whose peers must sign. Fabric's chaincode-level policy applies to the whole chaincode, so the default is BPPA AND BCC, and stricter rules are attached to individual records through key-level (state-based) policies [28] set when each record is created:

| Record (written by) | Endorsement policy | Effect |
|---|---|---|
| TENDER (R1, R2) | PE org AND BPPA | PE cannot alter a tender alone |
| BID (R3–R5, R8) | BPPA AND BCC (default) | PE cannot drop or delay a bid |
| AWARD (R9–R13) | PE org AND BPPA AND (CAG OR ACC) | Award decisions are witnessed by an auditor |
| Oracle facts (R4, R14, R16) | BPPA AND BCC; chaincode checks the oracle's signature | No unsigned external input |
| COMPLAINT (R11, R12) | BPPA AND CAG | Appeals are recorded independently |

The chaincode sets these policies on separate TENDER, AWARD and COMPLAINT keys, so the award decision carries the stricter policy.


# Consensus Mechanism

## Why SmartBFT is appropriate

1. **Insiders are the threat model.** Corruption means some node operators may act maliciously, not just crash. SmartBFT is Byzantine fault tolerant [17, 29]; Raft is not.
2. **Deterministic finality.** A block is final once a quorum signs it. There are no forks, so an award or a bid timestamp, once committed, is legally certain.
3. **Load is modest.** e-GP handled about one million tenders in its first fourteen years [5], roughly 75,000 a year. Even at ten transactions per tender life cycle and ten bids per tender, that is well under 0.1 transaction per second on average. Deadline-day peaks are therefore small, and BFT's all-to-all message overhead is affordable. Measured on the single-host network, 20 concurrent bidders on one tender sustained about 53 transactions per second.
4. **No token, low energy, native support.** Validators are known institutions, so no mining, staking or cryptocurrency is needed, and SmartBFT ships with Fabric v3 [18].

## Consensus flow (step by step)

Fabric uses an *execute-order-validate* pipeline [19], with SmartBFT in the ordering step (Figure 4):

1. **Proposal.** The bidder's app signs a proposal, e.g. `SubmitBid(tenderID, C, CID)`.
2. **Execution.** Endorsing peers of BPPA and BCC simulate the chaincode against their world state and produce a read-write set; nothing is written yet.
3. **Endorsement.** Each endorser signs the result and returns it.
4. **Submission.** The Gateway assembles the endorsements into a transaction envelope and sends it to the ordering service.
5. **Pre-prepare.** The current SmartBFT leader batches transactions into a block proposal and broadcasts it.
6. **Prepare.** Each orderer checks the proposal and broadcasts a prepare vote; it proceeds after collecting a quorum (5 of 7).
7. **Commit.** Orderers broadcast commit votes with their signature on the block; a block with 5 signatures is final.
8. **View change.** If the leader is silent, or a submitted transaction is not ordered within a timeout (censorship), followers vote to replace the leader and continue.
9. **Delivery and validation.** Peers receive the block, check the orderer signatures, re-check each transaction's endorsement policy, and run MVCC checks: a transaction whose read versions have changed is marked invalid.
10. **Commit.** Valid transactions update the world state and the chaincode event (e.g. `BidCommitted`) is emitted to applications.

![Figure 4. Consensus flow: execute-order-validate with SmartBFT ordering](diagrams/fig5-consensus-flow.png){width=5.0in}

## Fault tolerance guarantees

| Property | Guarantee with n = 7 orderers |
|---|---|
| Byzantine orderers tolerated | f = floor((n − 1)/3) = 2 |
| Quorum for a block | ceil((n + f + 1)/2) = 5 signatures |
| Safety | Two conflicting blocks can never both gather a quorum, even under network delays; holds with up to 2 malicious orderers |
| Liveness | Progress resumes after the network stabilises (partial synchrony); a faulty leader is replaced by view change |
| Censorship | A transaction ignored by the leader triggers a view change; bidders may submit through any gateway |
| Endorsement | A forged transaction needs colluding peers of several organisations (e.g. BPPA and BCC) |
| Double-processing | MVCC rejects conflicting transactions, e.g. two awards for one tender |
| Accountability | All votes are signed, so an orderer that signs two different blocks at the same height leaves cryptographic proof |
| Data durability | Full ledger copies at every organisation plus the DR site; IPFS replication factor 3 |

Byzantine tolerance covers the ordering of transactions. It does not make false inputs true; that risk is handled by the oracle design and failure modes in Section 8.


# Blockchain Data Structure

## Block header structure

ProcureChain-BD uses Fabric's native block format [19]. Each block has three parts:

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

**Hiding who has bid.** A plain `BID~tenderID~bidderID` key would show PE and observer peers which firms have bid before the deadline, which invites the intimidation of rivals that TIB describes [7]. In production the bid key therefore uses a pseudonym H(bidderID ∥ salt), and the pseudonym-to-bidder mapping sits in a BPPA/BCC private data collection until the tender is sealed (R6). The prototype uses plain IDs for readability.

Personal KYC data (NID numbers, ownership details) is kept in a private data collection shared only by BPPA and the registry oracle; the public ledger stores only its salted hash. CouchDB indexes on (docType, status) and (docType, peMSP) support dashboards and audits.

## Merkle tree usage

Fabric's `data_hash` is a flat hash over the block's transactions, and Fabric keeps no Merkle root over the world state (unlike Ethereum's Merkle-Patricia trie). ProcureChain-BD therefore adds Merkle trees [30] where proofs are useful:

1. **Bid-box seal.** When a tender closes, the chaincode builds a Merkle tree over the sorted bid commitments and stores the root (Figure 5). Leaves are hashed as SHA-256(0x00 ∥ C) and internal nodes as SHA-256(0x01 ∥ left ∥ right), which prevents a leaf from being passed off as an internal node. Any bidder can obtain an inclusion proof (for bid C in the figure, the siblings H3 and H01) and check that their bid was counted. This settles "your bid never arrived" disputes, and no bid can be added after the seal.
2. **Tender document package.** Each file of the tender document is a leaf; the root is the `docHash`. A bidder can verify one drawing without downloading the whole package, and an amendment shows exactly which files changed.
3. **Daily public anchoring.** Once a day the hashes of that day's blocks form a Merkle tree whose root is timestamped on Bitcoin through OpenTimestamps [31], which aggregates many roots into one Bitcoin transaction at no cost to the user. Anyone can later prove that the ledger existed in that form on that date, even if all consortium members colluded to rewrite it.

![Figure 5. Merkle bid-box seal; highlighted nodes form the inclusion proof for bid C](diagrams/fig6-merkle-seal.png){width=4.8in}


# Smart Contract Design

The procurement chaincode (Go, Fabric contract API) is the rulebook of the system. It turns the steps of the Public Procurement Rules into conditions that every endorsing peer checks independently. Figure 6 shows the tender life cycle as a state machine; each transition is guarded by one of the rules below. Day counts and percentages are configurable parameters to be set from the schedules of the Public Procurement Rules 2025 [3]; the values shown are illustrative.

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
| Payment | Finance Division iBAS++ [32] | Payment reference and date | R16 | Signed by Finance Division oracle |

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

# Conclusion and Limitations

ProcureChain-BD's mechanisms together remove the single point of control that makes today's records alterable. An official who wants to leak bids, add a late bid, change an estimate or rewrite an award would now need several independent organisations to collude, and would leave signed evidence behind.

The design has clear limits. A blockchain records inputs faithfully but cannot make them true, so fake inspection reports or cartels that agree prices off-line remain possible. The design mitigates these with multi-party attestations and red-flag analytics, not prevention. Its success also depends on governance: legal backing for the consortium, independent operators for the orderers, and trained officials. Next steps are to pilot the design on a small set of procuring entities and deploy the chaincode on a multi-organisation test network to measure performance. Later work could add zero-knowledge proofs so that bidders can show eligibility without revealing commercial data.


# References {-}

1. Bangladesh Public Procurement Authority, "About BPPA," Dec. 2, 2024. [Online]. Available: https://bppa.gov.bd/about-cptu/central-procurement-technical-unit.html (accessed Nov. 4, 2026).
2. OGR Legal, "Public Procurement (Amendment) Ordinance, 2025," May 2025. [Online]. Available: https://resource.ogrlegal.com/posts/2025-05-public-procurement-amendment/ (accessed Nov. 4, 2026).
3. Bangladesh Public Procurement Authority, "Public Procurement Rules, 2025." [Online]. Available: https://www.bppa.gov.bd/ (accessed Nov. 4, 2026).
4. Bangladesh Public Procurement Authority, "No offline tendering from 1 July, 2026," May 20, 2026. [Online]. Available: https://bppa.gov.bd/media-communication/news-1555.html (accessed Nov. 4, 2026).
5. UNB, "E-GP system sees record surge in tenders, registrations: BPPA," The Business Standard, Dec. 9, 2025. [Online]. Available: https://www.tbsnews.net/node/1305721 (accessed Nov. 4, 2026).
6. Transparency International, "Bangladesh – Corruption Perceptions Index 2025." [Online]. Available: https://www.transparency.org/en/countries/bangladesh (accessed Nov. 4, 2026).
7. Transparency International Bangladesh, "e-Procurement in Bangladesh: Market Concentration, Collusion, and Political Influence," Feb. 25, 2025. [Online]. Available: https://ti-bangladesh.org/en/articles/research/7211 (accessed Nov. 4, 2026).
8. "5pc contractors grab 61pc of e-GP projects: TIB," The Financial Express, Feb. 25, 2025. [Online]. Available: https://thefinancialexpress.com.bd/national/5pc-contractors-grab-61pc-of-e-gp-projects-tib (accessed Nov. 4, 2026).
9. Transparency International Bangladesh, "Public Procurement Faces Competitiveness Challenges as Corrupt Quarters Take Control of Market," Sep. 25, 2023. [Online]. Available: https://ti-bangladesh.org/en/articles/story/6770 (accessed Nov. 4, 2026).
10. "Public procurement contracts: Collusion still key in winning," The Daily Star, Sep. 16, 2020. [Online]. Available: https://www.thedailystar.net/frontpage/news/public-procurement-contracts-collusion-still-key-winning-1962517 (accessed Nov. 4, 2026).
11. VdB Loi, "Procurement reform 2025: New rules, wider access and greater flexibility," Jul. 1, 2025. [Online]. Available: https://vdb-loi.com/bd_publications/procurement-reform-2025-new-rules-wider-access-and-greater-flexibility/ (accessed Nov. 4, 2026).
12. K. Wüst and A. Gervais, "Do you need a blockchain?," in Proc. Crypto Valley Conf. Blockchain Technology (CVCBT), Zug, Switzerland, Jun. 2018, pp. 45–54.
13. World Economic Forum, "Exploring Blockchain Technology for Government Transparency: Blockchain-Based Public Procurement to Reduce Corruption," Insight Report, Jun. 2020. [Online]. Available: https://www.weforum.org/publications/exploring-blockchain-technology-for-government-transparency-to-reduce-corruption/ (accessed Nov. 4, 2026).
14. ICT Division, Government of the People's Republic of Bangladesh, National Blockchain Strategy: Bangladesh – Pathway to be a Blockchain-enabled Nation, Mar. 2020.
15. "Virtual asset, currency use restricted," The Financial Express, Sep. 16, 2022. [Online]. Available: https://today.thefinancialexpress.com.bd/print/virtual-asset-currency-use-restricted-1663263085 (accessed Nov. 4, 2026).
16. M. Castro and B. Liskov, "Practical Byzantine fault tolerance," in Proc. 3rd USENIX Symp. Operating Systems Design and Implementation (OSDI), New Orleans, LA, USA, Feb. 1999, pp. 173–186.
17. A. Barger, Y. Manevich, H. Meir, and Y. Tock, "A Byzantine fault-tolerant consensus library for Hyperledger Fabric," in Proc. IEEE Int. Conf. Blockchain Cryptocurrency (ICBC), May 2021, pp. 1–9, doi: 10.1109/ICBC51069.2021.9461099.
18. Hyperledger Fabric, "Release v3.0.0," GitHub, Sep. 2024. [Online]. Available: https://github.com/hyperledger/fabric/releases/tag/v3.0.0 (accessed Nov. 4, 2026).
19. E. Androulaki et al., "Hyperledger Fabric: A distributed operating system for permissioned blockchains," in Proc. 13th EuroSys Conf., Porto, Portugal, Apr. 2018, pp. 1–15, doi: 10.1145/3190508.3190538.
20. J. Benet, "IPFS – Content addressed, versioned, P2P file system," arXiv:1407.3561, Jul. 2014.
21. National Institute of Standards and Technology, "Secure Hash Standard (SHS)," FIPS PUB 180-4, Aug. 2015.
22. National Institute of Standards and Technology, "Digital Signature Standard (DSS)," FIPS PUB 186-5, Feb. 2023.
23. UNB, "Parliament passes law allowing digital evidences in court trial," Nov. 3, 2022. [Online]. Available: https://unb.com.bd/category/Bangladesh/parliament-passes-law-allowing-digital-evidences-in-court-trial/103884 (accessed Nov. 4, 2026).
24. E. Barker, "Recommendation for key management: Part 1 – General," NIST SP 800-57 Part 1 Rev. 5, May 2020.
25. T. P. Pedersen, "A threshold cryptosystem without a trusted party," in Advances in Cryptology – EUROCRYPT '91, LNCS vol. 547. Berlin, Germany: Springer, 1991, pp. 522–526.
26. A. Shamir, "How to share a secret," Commun. ACM, vol. 22, no. 11, pp. 612–613, Nov. 1979.
27. Open Contracting Partnership, "Open Contracting Data Standard, v1.1.5." [Online]. Available: https://standard.open-contracting.org/latest/en/ (accessed Nov. 4, 2026).
28. Hyperledger Fabric, "Endorsement policies – Setting key-level endorsement policies," Fabric documentation. [Online]. Available: https://hyperledger-fabric.readthedocs.io/en/latest/endorsement-policies.html (accessed Nov. 4, 2026).
29. L. Lamport, R. Shostak, and M. Pease, "The Byzantine generals problem," ACM Trans. Program. Lang. Syst., vol. 4, no. 3, pp. 382–401, Jul. 1982.
30. R. C. Merkle, "A digital signature based on a conventional encryption function," in Advances in Cryptology – CRYPTO '87, LNCS vol. 293. Berlin, Germany: Springer, 1988, pp. 369–378.
31. OpenTimestamps, "OpenTimestamps: A timestamping proof standard." [Online]. Available: https://opentimestamps.org/ (accessed Nov. 4, 2026).
32. TBS Report, "Contractors to get bill online from now," The Business Standard, Jun. 14, 2023. [Online]. Available: https://www.tbsnews.net/node/649674 (accessed Nov. 4, 2026).
