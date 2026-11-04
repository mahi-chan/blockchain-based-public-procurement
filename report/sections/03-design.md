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

A public chain fails on three counts: tender and bidder data are commercially sensitive, every transaction would need a cryptocurrency fee, and Bangladesh Bank has repeatedly warned that virtual currency transactions are not authorised {bb2022}. A private chain run by BPPA alone would reproduce today's problem, because the operator could still rewrite its own log. The consortium model places validation power with several bodies that check one another: BPPA, the Finance Division, the Comptroller and Auditor General (CAG), the Anti-Corruption Commission (ACC), Bangladesh Bank, Bangladesh Computer Council (BCC) and an independent civil-society or academic node. This matches the "multiple mutually distrusting writers, no always-online trusted third party" case where a permissioned blockchain is justified {wust}. Public transparency is restored separately through a read-only portal and public anchoring (Section 7.4).

## Consensus: Byzantine fault tolerant ordering (SmartBFT)

The threat in procurement is not only crashed servers but dishonest insiders who may run a node. A crash-fault-tolerant protocol such as Raft assumes every node is honest, so a captured leader could reorder or censor bids. Proof of Work wastes energy and gives only probabilistic finality, and Proof of Stake requires a tradable token. We therefore choose a PBFT-family protocol {pbft}: the SmartBFT ordering service of Hyperledger Fabric v3 {smartbft}{fabric3}. It tolerates f Byzantine orderers out of n = 3f + 1 and gives immediate, irreversible finality, which matters legally: a published award cannot be undone by a chain reorganisation. Section 6 details the protocol.

## Platform: Hyperledger Fabric v3

| Need | Fabric v3 | Hyperledger Besu (QBFT) | R3 Corda |
|---|---|---|---|
| Multi-agency approval per transaction | Endorsement policies, incl. key-level | Contract logic only | Notary + signatures |
| Confidential data among subsets | Private data collections, channels | Limited (private transactions) | Point-to-point by design |
| BFT ordering | SmartBFT (native in v3) | QBFT | BFT notary (optional) |
| Rich world-state queries | CouchDB JSON queries | Key-value only | SQL vault |
| Language, token | Go/Java/JS; no token | Solidity; Ether exists | Kotlin/Java; no token |

Fabric is chosen because its execute-order-validate architecture {fabric} lets us state, as policy, *which* organisations must sign each kind of transaction. This turns the legal principle of separation of duties into a cryptographic rule. Chaincode is written in Go.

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

IPFS addresses content by its hash {ipfs}, so a document fetched from any node can be checked against the CID recorded on the ledger. Figure 2 traces how data moves between the two layers through the tender lifecycle.

![Figure 2. Data flow between off-chain storage, oracles and the ledger](diagrams/fig2-data-flow.png){width=3.0in}
