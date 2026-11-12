# Consensus Mechanism

## Why SmartBFT is appropriate

1. **Insiders are the threat model.** Corruption means some node operators may act maliciously, not just crash. SmartBFT is Byzantine fault tolerant {smartbft}{byz}; Raft is not.
2. **Deterministic finality.** A block is final once a quorum signs it. There are no forks, so an award or a bid timestamp, once committed, is legally certain.
3. **Load is modest.** e-GP handled about one million tenders in its first fourteen years {egp2025}, roughly 75,000 a year. Even at ten transactions per tender life cycle and ten bids per tender, that is well under 0.1 transaction per second on average. Deadline-day peaks are therefore small, and BFT's all-to-all message overhead is affordable. Measured on the single-host network, 20 concurrent bidders on one tender sustained about 53 transactions per second.
4. **No token, low energy, native support.** Validators are known institutions, so no mining, staking or cryptocurrency is needed, and SmartBFT ships with Fabric v3 {fabric3}.

## Consensus flow (step by step)

Fabric uses an *execute-order-validate* pipeline {fabric}, with SmartBFT in the ordering step (Figure 4):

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
