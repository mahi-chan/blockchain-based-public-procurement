# Problem Definition

## The real-world problem

Public procurement is the largest channel of government spending in Bangladesh. According to the Bangladesh Public Procurement Authority (BPPA), about 85% of the Annual Development Programme and about 45% of the national budget, roughly USD 30 billion a year, is spent through procurement {aboutbppa}. Procurement is governed by the Public Procurement Act 2006 as amended in 2025 and the new Public Procurement Rules 2025, which replaced the 2008 Rules on 28 September 2025 {ord2025}{ppr2025}. Since 1 July 2026 every tender must go through the national electronic Government Procurement (e-GP) portal operated by BPPA {offline}. By late 2025 the portal had handled more than one million tenders from about 14,000 procuring entities and 143,000 registered tenderers {egp2025}.

Digitisation has not removed corruption. Bangladesh scored 24 out of 100 on Transparency International's 2025 Corruption Perceptions Index, ranking 150th of 182 countries {cpi}. Transparency International Bangladesh (TIB) found that in the ten highest-spending ministries the top 5% of contractors won 61% of total e-GP contract value {tib2025}{fe2025}. The same study concluded that e-GP had not significantly reduced political influence or collusive bidding through syndicates {tib2025}, and an earlier TIB analysis found that one contract in five received a single bid {tib2023}. Earlier TIB work reported local power-holders deciding who may submit tenders {ds2020}.

## Limitations of the current system

1. **A single operator controls the record.** e-GP is a centralised database. Its logs, timestamps and documents are held and administered by one authority, so an insider with database access could alter a record or a timestamp, and outsiders have no independent way to detect it.
2. **Sealed bids rely on trust.** Confidentiality before opening depends on access controls. An administrator or colluding official who reads bids early can pass prices to a favoured firm.
3. **Evaluation discretion is opaque.** Committees can declare competitors non-responsive. The reasons are not visible to the public, and responsibility for each decision is hard to trace.
4. **Estimates and amendments can be gamed.** Late addenda, short bidding windows and estimates adjusted after bids are seen all favour insiders. Until 2025 the rules also capped bid prices within ±10% of the official estimate (5% for limited tendering), which made the estimate itself valuable inside information {vdb}.
5. **Weak follow-through after award.** Variation orders, inspection reports and payments sit in separate systems, so work certified but not done, and delayed payments, are hard to trace.
6. **Limited public verifiability.** Citizens and journalists can read what the portal publishes, but they cannot prove that a published record is complete or unchanged.

## Why blockchain is suitable

The core need is a shared record that several mutually distrusting parties write to, with no party trusted to keep it honestly alone. The parties are procuring entities, BPPA, auditors, the anti-corruption agency, banks, bidders and the public. This is the situation in which a permissioned blockchain is justified rather than an ordinary database {wust}. Blockchain adds four properties the current system lacks:

- **Tamper evidence** across many independent organisations;
- **procurement rules executed as code** for deadlines, bid opening, award and complaints;
- **separation of duties** enforced by multi-agency signatures;
- **verifiable transparency** through hashes, Merkle proofs and public anchoring.

An international proof of concept for Colombia, by the World Economic Forum with the Inter-American Development Bank, suggested that blockchain could make procurement more transparent. It also found weaknesses in fully permissionless networks {wef}, and Bangladesh's own National Blockchain Strategy lists public procurement as a candidate use case {strategy}. ProcureChain-BD therefore keeps the e-GP user experience and adds a consortium blockchain as its integrity layer.
