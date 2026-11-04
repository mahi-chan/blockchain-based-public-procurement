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

Procuring entities run peers but **not** orderers: they are the parties whose decisions are being checked, so ordering power sits with oversight bodies.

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
| Public portal | HTTPS REST serving OCDS-format JSON {ocds} |

## Validator and participant selection

Membership is permissioned by law, not won by stake or computing power. The seven ordering organisations are named in the governing regulation, and each must run its node to an agreed service level. Fabric's default MAJORITY policies would let the many PE organisations out-vote the oversight bodies, so channel-configuration and chaincode-lifecycle policies are set explicitly to BPPA AND CAG AND ACC AND a majority of all organisations. Changes to the consenter set require at least five of the seven orderer organisations, so a minority cannot pack the validator set. Bidders join after KYC through the bidder registry (rule R0), and officials receive role certificates from their organisation's CA.

Endorsement policies decide whose peers must sign. Fabric's chaincode-level policy applies to the whole chaincode, so the default is BPPA AND BCC, and stricter rules are attached to individual records through key-level (state-based) policies {sbe} set when each record is created:

| Record (written by) | Endorsement policy | Effect |
|---|---|---|
| TENDER (R1, R2) | PE org AND BPPA | PE cannot alter a tender alone |
| BID (R3–R5, R8) | BPPA AND BCC (default) | PE cannot drop or delay a bid |
| AWARD (R9–R13) | PE org AND BPPA AND (CAG OR ACC) | Award decisions are witnessed by an auditor |
| Oracle facts (R4, R14, R16) | BPPA AND BCC; chaincode checks the oracle's signature | No unsigned external input |
| COMPLAINT (R11, R12) | BPPA AND CAG | Appeals are recorded independently |

In the prototype chaincode the key-level policy is implemented for TENDER records; award fields are kept inside the tender record, and a production version would move them to a separate AWARD key carrying the stricter policy.
