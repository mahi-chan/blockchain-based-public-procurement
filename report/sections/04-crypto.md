# Cryptographic Foundation

## Hash function: SHA-256

SHA-256 {fips180} is used throughout because it is Fabric's default, is standardised by NIST, and has 128-bit collision resistance. Its uses are:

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

Every transaction proposal, endorsement, block and consensus message is signed with ECDSA over NIST curve P-256 with SHA-256 {fips186}, the Fabric default. Fabric normalises signatures to the "low-S" form so that a valid signature cannot be altered into a second valid one. A SmartBFT block carries signatures from a quorum of orderers, so a peer can verify that the block was agreed and not forged by one node. Because each signer holds a certificate bound to a named official or firm, signatures provide **non-repudiation**: an official who approves an award cannot later deny it. Bangladesh law recognises digital signatures issued under the licensed certifying-authority regime, and the 2022 amendment to the Evidence Act makes digital records and signatures admissible in court {evidence}.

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

Certificates carry a `role` attribute (for example `PE_OFFICIAL`, `TEC_CHAIR`, `BIDDER`) that chaincode checks before any action. Keys are generated inside the token or HSM and never exported. Compromised or departing users are revoked through certificate revocation lists added to the channel's MSP configuration. The lifecycle (generation, distribution, rotation, revocation, destruction) follows NIST SP 800-57 {sp80057}.

## Bid confidentiality and threshold opening

Each bid package is encrypted with a fresh AES-256-GCM key, and that key is encrypted to the tender's public opening key. The matching private key is never held by one person: five share-holders run a distributed key generation {pedersen} so that any three can decrypt and two cannot. One share belongs to a Tender Opening Committee (TOC) member of the procuring entity and one each to TOC members of BPPA, CAG, ACC and BCC, so the procuring entity plus any one ally holds two shares and cannot reach the threshold. (Plain Shamir secret sharing {shamir} would need a trusted dealer who briefly knows the whole key, so it is only a fallback.) Shares are combined only after the chaincode has recorded opening approvals from three organisations (at most one from the procuring entity) and moved the tender to OPENED (rule R7). Leaking bids early therefore needs collusion across organisations, and every approval is recorded on-chain. All node-to-node and client connections use mutually authenticated TLS 1.3. The full message sequence appears in Figure 7 (Section 8).
