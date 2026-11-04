# Research notes: Public Procurement Transparency (Bangladesh e-GP + Hyperledger Fabric v3)

Compiled 4 Nov 2026. Each fact was checked against a fetched page or source file unless the table says otherwise. Fabric facts were checked directly against source code on GitHub (raw files) and the official readthedocs pages.

## Corrections to plan assumptions

- **The rules in force are PPR 2025, not PPR 2008.** The Public Procurement Rules, 2025 (154 Rules, 21 Schedules) took effect on **28 Sept 2025** and replaced PPR 2008 [3][5]. The amended PPA took effect the same day [3][5]. Write the report against PPA 2006 (as amended) plus PPR 2025.
- **The PPA was amended twice.** First came the Public Procurement (Amendment) **Ordinance, 2025 (Ordinance No. XVI of 2025)**, published in the gazette on **4 May 2025** [2][4] and brought into effect on 28 Sept 2025 [5]. Parliament then ratified it as the **Public Procurement (Amendment) Act, 2026**, published on **10 Apr 2026** [5]. BPPA's listing shows that gazette with an upload date of 30/04/2026 [1]. A draft **Public Procurement (Second Amendment) Act, 2026** is open for public comment and has not been enacted [3].
- **The ±10% official-cost-estimate rule and the lotteries it caused are gone.** PPR 2025 removes the "10% (plus-minus) price cap in national works procurement" [3]. A law-firm summary says the old caps were 10% for national competitive tenders and **5% for limited tendering** [21]. Your plan tied ±10% to LTM, which is inaccurate. Describe the cap and lottery as the *pre-2025* problem and do not build a smart-contract threshold on it.
- **e-GP is now mandatory for all procurement.** The amended s.65(1) requires e-GP, and any exception needs prior BPPA approval [2][3]. BPPA stopped approving exemptions after 30 June 2026 and allowed no offline tendering from 1 July 2026 [5].
- **The BPPA Act is Act No. 32 of 2023.** Parliament passed it on 10 Sept 2023 and the President assented on 18 Sept 2023 [6].
- **The ADP share is higher than ~70%.** BPPA's own figure is "about 85 per cent of the ADP" and "about 45 per cent of the national budget", about USD 30 billion a year [6]. ~70% is an older World Bank estimate (not fetched, see Unverified).
- **The TIB numbers come from three different studies. Do not mix them.**
  - 2025 study: "e-Procurement in Bangladesh: Market Concentration, Collusion, and Political Influence" (25 Feb 2025). The top 5% of contractors in the top-10 ministries got 61.31% of contract value [11].
  - 2023 study: "e-Government Procurement in Bangladesh: A Trend Analysis of Competitiveness" (25 Sept 2023). About 1 in 5 contracts were single-bid [12].
  - 2020 study: the e-GP governance study [13].
  - The TIB 2025 summary page also says "top 5% of contractors control nearly 30% of e-contracts" [10]. That is a different measure from the 61.31% value share.
- **CPI 2025 is out.** Bangladesh scored 24/100 and ranked 150 of 182 [14]. Media saying "13th most corrupt" count from the bottom [15].
- **The national blockchain strategy has a different title.** The document is "**National Blockchain Strategy: Bangladesh — Pathway to be a Blockchain-enabled Nation**", ICT Division, **March 2020** [18]. It is not called "National Strategy for Blockchain Technology".
- **The WEF Colombia project was a proof of concept on public, permissionless Ethereum** [23]. It was not a live deployment and not a permissioned system. The report found "unanticipated vulnerabilities with fully permissionless blockchain networks" [23]. This contrast supports the choice of a permissioned Fabric design.
- **Fabric v3.0.0 dates.** The release notes are dated 17 Sept 2024 and the GitHub release was published on 20 Sept 2024 [26]. The current release line is v3.1.x; v3.1.5 was published 18 June 2026 [26].
- **Your SmartBFT quorum formula is correct**, and so are your assumptions on Ed25519, data_hash and header hash (see table). Fabric v3.0.0 pinned `hyperledger-labs/SmartBFT`, while current Fabric main pins `hyperledger/SmartBFT v1.0.2`. The quorum code is identical in both [28].
- **Block metadata indices.** LAST_CONFIG (1) and ORDERER (3) are deprecated. SIGNATURES (0), TRANSACTIONS_FILTER (2) and COMMIT_HASH (4) are not [30].
- **fabric-contract-api-go.** The latest version is **v2.2.4** (12 Oct 2026). Its go.mod declares **go 1.26.7** [32].
- **Not verified, so do not state them as fact:** the PPR 2025 day-counts (tender submission periods, notification of intention to award / standstill, complaint windows, and the 28-day performance security). The 28-day figure is confirmed only for PPR 2008-era documents. See Unverified.

## Verified facts

| ID | Claim (as the report could state it) | Ref | Confidence | Note |
|---|---|---|---|---|
| A1 | The Public Procurement Act, 2006 is Act No. XXIV of 2006. | [2] | partly verified | Law-firm source. BPPA lists the Act but does not show its number in page text [1]. |
| A2a | The PPA 2006 was amended by the Public Procurement (Amendment) Ordinance, 2025 (Ordinance No. XVI of 2025), published in the gazette on 4 May 2025. | [2][4] | verified | BPPA [4] gives the date. BPPA's PDF filename gives "No-16-of-2025" [1]. |
| A2b | The Public Procurement Rules, 2025 (154 Rules, 21 Schedules) replaced PPR 2008. They took effect on 28 September 2025, together with the amended Act. | [3][5] | verified | |
| A2c | The Ordinance was ratified as the Public Procurement (Amendment) Act, 2026, published on 10 April 2026. | [5][1] | verified | BPPA's listing date is 30/04/2026 [1]. |
| A2d | PPR 2025 makes e-GP mandatory, requires disclosure of beneficial ownership of contract awardees, introduces Sustainable Public Procurement, and creates a Debarment Board. | [3] | verified | From BPPA's list of changes. |
| A2e | Offline tendering is not permitted from 1 July 2026, and no e-GP exemption applications were approved after 30 June 2026. | [5] | verified | BPPA, 20 May 2026. |
| A3 | The Bangladesh Public Procurement Authority Act, 2023 (Act No. 32 of 2023) turned CPTU into BPPA. Parliament passed it on 10 Sept 2023 and the President assented on 18 Sept 2023. | [6] | verified | |
| A4a | The national e-GP portal (eprocure.gov.bd) was inaugurated on 2 June 2011. | [7] | verified | |
| A4b | Between 2012 and 4 March 2024, 785,997 tenders worth an estimated Tk 822,598 crore were invited through e-GP. 1,456 procuring agencies were registered. | [7] | verified | BPPA official figures. |
| A4c | As of 30 Nov 2025, cumulative e-GP tenders passed 10 lakh (1 million). There were 143,374 registered tenderers, 1,499 procuring agencies and 14,175 procuring entities. | [8] | verified | BPPA data reported by UNB/TBS on 9 Dec 2025. The value is printed as "Tk10.29 lakh" (unit garbled, probably lakh crore), so do not cite the value. |
| A4d | In its second phase, e-GP added an e-Contract Management System (e-CMS) covering work plans, milestones, variation orders, running bills, contractor rating and completion certificates. | [9] | verified | |
| A5 | About 45% of the national budget and about 85% of the ADP is spent on public procurement, equivalent to about USD 30 billion a year. | [6] | verified | BPPA page dated 2 Dec 2024. Other BPPA/BSS items give 75–80%, so you can say "75–85%". |
| A6a | TIB (25 Feb 2025), *e-Procurement in Bangladesh: Market Concentration, Collusion, and Political Influence*: the top 5% of contractors in the 10 highest-spending ministries won 61.31% of total contract value. In the Ministry of Housing and Public Works the figure was 74.96%. | [10][11] | verified | Title from TIB [10], figures from FE [11]. Period 2012–2025 (FE prints "2012-2014", which looks like a typo). |
| A6b | The same TIB study says the top 5% of contractors control nearly 30% of e-contracts, one in five contracts is single-bid, and about 46% of contracts receive fewer than four bids. It concludes e-GP has not significantly reduced corruption, political influence or collusive bidding through syndication. | [10] | verified | |
| A6c | TIB (25 Sept 2023), *e-Government Procurement in Bangladesh: A Trend Analysis of Competitiveness*, analysed more than 4.5 lakh work orders from 2012–2023. One in five e-GP contracts was single-bid, and one in four under OTM. | [12] | verified | |
| A6d | TIB (Sept 2020) found that political influence, collusion and syndication still play a key role in winning contracts, and that in some areas local MPs decide who submits tenders. | [13] | verified | From Daily Star coverage. |
| A8 | In TI's CPI 2025, Bangladesh scored 24/100 and ranked 150 of 182. | [14] | verified | TI official page. 2024 score was 23, implied by "+1" [15]. |
| A10 | Bangladesh Bank issued a cautionary notice on Bitcoin and virtual currency in Dec 2017. On 15 Sept 2022 it stated that any transaction to obtain virtual assets or virtual currencies "is not permitted". | [16][17] | verified | 2014 notice not verified. |
| A11 | ICT Division, *National Blockchain Strategy: Bangladesh – Pathway to be a Blockchain-enabled Nation* (March 2020), mentions procurement among its use cases. | [18] | verified | Read from the PDF text (third-party copy of the government document). |
| A12 | The Evidence (Amendment) Bill, 2022 was passed on 3 Nov 2022. It makes digital records (audio, video, CCTV, drone, phone, hardware and software records), digital signatures and certificates admissible as evidence. | [19] | verified | |
| A13 | iBAS++ is the Government's integrated budget and accounting system. Since June 2023, contractors' bills under e-GP have been paid online through iBAS++ using e-GP's e-CMS module. | [20] | verified | The source does not mention EFT for this flow. |
| A7a | The amended framework removed the bid price cap: previously ±10% for national competitive tenders and 5% for limited tendering. | [3][21] | verified | Lotteries not verified. |
| B1 | WEF (June 2020), *Exploring Blockchain Technology for Government Transparency: Blockchain-Based Public Procurement to Reduce Corruption*, with the IDB and Colombia's Office of the Inspector General. It was an Ethereum-based proof of concept for Colombia's school-meals programme. | [22][23] | verified | WEF page returned 403. Details from Global Government Forum, 26 June 2020. Lead authors: Rachel Davidson Raycraft and Ashley Lannquist. |
| B2 | The Open Contracting Data Standard, a core product of the Open Contracting Partnership, is at version 1.1.5. | [24] | verified | |
| B3 | The OECD Recommendation of the Council on Public Procurement (OECD/LEGAL/0411) was adopted in February 2015, has 12 principles, and replaced the 2008 integrity Recommendation. | [25] | partly verified | From search-result excerpts only. Page fetch was blocked. |
| C1a | Fabric v3.0.0 (release notes dated 17 Sept 2024) is the first Fabric release with a BFT ordering service, based on the SmartBFT library. It requires channel capability V3_0. | [26][27] | verified | |
| C1b | SmartBFT computes f = ⌊(n−1)/3⌋ and quorum q = ⌈(n+f+1)/2⌉. For n = 7, f = 2 and q = 5. | [28] | verified | Source: `internal/bft/util.go` `computeQuorum`, checked in hyperledger/SmartBFT v1.0.2. |
| C2 | Fabric v3.0 supports Ed25519 for MSP functions in addition to ECDSA. It requires the V3_0 capability. | [26][27] | verified | |
| C3 | The block `data_hash` is SHA-256 over the plain concatenation of the block's transaction envelopes (`bytes.Join(b.GetData(), nil)`). It is a flat hash, not a Merkle tree. | [29] | verified | `protoutil/blockutils.go` `ComputeBlockDataHash`. |
| C4 | The block header hash is SHA-256 over the ASN.1 DER encoding of {Number, PreviousHash, DataHash}. | [29] | verified | `BlockHeaderBytes`/`BlockHeaderHash`. |
| C5 | Block metadata indices: SIGNATURES=0, LAST_CONFIG=1 (deprecated), TRANSACTIONS_FILTER=2, ORDERER=3 (deprecated), COMMIT_HASH=4. | [30] | verified | fabric-protos `common/common.proto`. |
| C6a | Fabric supports key-level (state-based) endorsement policies, which override chaincode- or collection-level policies for specific keys. | [33] | verified | |
| C6b | Fabric supports private data collections. | [34] | verified | |
| C6c | Fabric Gateway, a peer service that collects endorsements and submits transactions for clients, was introduced in v2.4. | [35] | verified | |
| C6d | Fabric validates transactions with MVCC: the read set records key versions, and a transaction is invalidated if any read version has changed by commit time. | [36] | verified | |
| C6e | Go chaincode can check the caller's identity with `ctx.GetClientIdentity()` (cid package): GetID, GetMSPID, GetAttributeValue, AssertAttributeValue, HasOUValue. | [31][32] | verified | `fabric-chaincode-go/v2/pkg/cid`. |
| C7 | Fabric accepts only low-S ECDSA signatures (s ≤ n/2) and normalizes signatures to low-S when signing (`ToLowS`). This protects against signature malleability. | [37] | verified | `fabric-lib-go/bccsp/utils/ecdsa.go` (v1.1.5, used by Fabric). Applies to ECDSA only. |
| C8 | The latest fabric-contract-api-go is v2.2.4 (12 Oct 2026). Its go.mod declares Go 1.26.7. | [32] | verified | |
| D | Bibliographic details for [38]–[50] were checked against Crossref, arXiv or USENIX metadata. | — | verified | See the References list. Castro & Liskov page numbers come from my own knowledge (no DOI). |

## References (IEEE)

[1] Bangladesh Public Procurement Authority, "Public Procurement Related Act." [Online]. Available: https://bppa.gov.bd/procurement-policy-and-procedure-documents/procurement-act.html (accessed Nov. 4, 2026).

[2] OGR Legal, "Public Procurement (Amendment) Ordinance, 2025," May 2025. [Online]. Available: https://resource.ogrlegal.com/posts/2025-05-public-procurement-amendment/ (accessed Nov. 4, 2026).

[3] Bangladesh Public Procurement Authority, "Home – Public Procurement Rules, 2025." [Online]. Available: https://www.bppa.gov.bd/ (accessed Nov. 4, 2026).

[4] Bangladesh Public Procurement Authority, "BPPA informs journalists of proposed Public Procurement Rules, 2025," Sep. 7, 2025. [Online]. Available: https://bppa.gov.bd/media-communication/news-1511.html (accessed Nov. 4, 2026).

[5] Bangladesh Public Procurement Authority, "No offline tendering from 1 July, 2026," May 20, 2026. [Online]. Available: https://bppa.gov.bd/media-communication/news-1555.html (accessed Nov. 4, 2026).

[6] Bangladesh Public Procurement Authority, "About BPPA," Dec. 2, 2024. [Online]. Available: https://bppa.gov.bd/about-cptu/central-procurement-technical-unit.html (accessed Nov. 4, 2026).

[7] Bangladesh Public Procurement Authority, news item on e-GP statistics, Mar. 6, 2024. [Online]. Available: https://www.bppa.gov.bd/media-communication/news-1446.html (accessed Nov. 4, 2026).

[8] UNB, "E-GP system sees record surge in tenders, registrations: BPPA," *The Business Standard*, Dec. 9, 2025. [Online]. Available: https://www.tbsnews.net/node/1305721 (accessed Nov. 4, 2026).

[9] Bangladesh Public Procurement Authority, "National e-GP Portal." [Online]. Available: https://www.eprocure.gov.bd/ (accessed Nov. 4, 2026).

[10] Transparency International Bangladesh, "e-Procurement in Bangladesh: Market Concentration, Collusion, and Political Influence," Feb. 25, 2025. [Online]. Available: https://ti-bangladesh.org/en/articles/research/7211 (accessed Nov. 4, 2026).

[11] "5pc contractors grab 61pc of e-GP projects: TIB," *The Financial Express*, Feb. 25, 2025. [Online]. Available: https://thefinancialexpress.com.bd/national/5pc-contractors-grab-61pc-of-e-gp-projects-tib (accessed Nov. 4, 2026).

[12] Transparency International Bangladesh, "Public Procurement Faces Competitiveness Challenges as Corrupt Quarters Take Control of Market," Sep. 25, 2023. [Online]. Available: https://ti-bangladesh.org/en/articles/story/6770 (accessed Nov. 4, 2026).

[13] "Public procurement contracts: Collusion still key in winning," *The Daily Star*, Sep. 16, 2020. [Online]. Available: https://www.thedailystar.net/frontpage/news/public-procurement-contracts-collusion-still-key-winning-1962517 (accessed Nov. 4, 2026).

[14] Transparency International, "Bangladesh – Corruption Perceptions Index 2025." [Online]. Available: https://www.transparency.org/en/countries/bangladesh (accessed Nov. 4, 2026).

[15] "Bangladesh ranks 13th in corruption in 2025, slips one notch despite higher score," *Prothom Alo*, Feb. 10, 2026. [Online]. Available: https://en.prothomalo.com/bangladesh/a6tuey7qzy (accessed Nov. 4, 2026).

[16] "BB issues bitcoin cautionary notice," *The Financial Express*, Dec. 27, 2017. [Online]. Available: https://thefinancialexpress.com.bd/economy/bb-issues-bitcoin-cautionary-notice-1514385899 (accessed Nov. 4, 2026).

[17] "Virtual asset, currency use restricted," *The Financial Express*, Sep. 16, 2022. [Online]. Available: https://today.thefinancialexpress.com.bd/print/virtual-asset-currency-use-restricted-1663263085 (accessed Nov. 4, 2026).

[18] ICT Division, Government of the People's Republic of Bangladesh, *National Blockchain Strategy: Bangladesh – Pathway to be a Blockchain-enabled Nation*, Mar. 2020. [Online]. Available: https://cdn2.ogrlegal.com/files/telecom/policy/National_Blockchain_Strategy_Bangladesh.pdf (accessed Nov. 4, 2026).

[19] UNB, "Parliament passes law allowing digital evidences in court trial," Nov. 3, 2022. [Online]. Available: https://unb.com.bd/category/Bangladesh/parliament-passes-law-allowing-digital-evidences-in-court-trial/103884 (accessed Nov. 4, 2026).

[20] TBS Report, "Contractors to get bill online from now," *The Business Standard*, Jun. 14, 2023. [Online]. Available: https://www.tbsnews.net/node/649674 (accessed Nov. 4, 2026).

[21] VdB Loi, "Procurement reform 2025: New rules, wider access and greater flexibility," Jul. 1, 2025. [Online]. Available: https://vdb-loi.com/bd_publications/procurement-reform-2025-new-rules-wider-access-and-greater-flexibility/ (accessed Nov. 4, 2026).

[22] World Economic Forum, "Exploring Blockchain Technology for Government Transparency: Blockchain-Based Public Procurement to Reduce Corruption," Insight Report, Jun. 2020. [Online]. Available: https://www.weforum.org/publications/exploring-blockchain-technology-for-government-transparency-to-reduce-corruption/ (accessed Nov. 4, 2026).

[23] I. Hall, "Colombian blockchain trial cause for 'cautious optimism', says WEF," *Global Government Forum*, Jun. 26, 2020. [Online]. Available: https://www.globalgovernmentforum.com/colombian-blockchain-trial-cause-for-cautious-optimism-says-wef (accessed Nov. 4, 2026).

[24] Open Contracting Partnership, "Open Contracting Data Standard, v1.1.5." [Online]. Available: https://standard.open-contracting.org/latest/en/ (accessed Nov. 4, 2026).

[25] OECD, "Recommendation of the Council on Public Procurement," OECD/LEGAL/0411, Feb. 2015. [Online]. Available: https://legalinstruments.oecd.org/en/instruments/OECD-LEGAL-0411 (accessed Nov. 4, 2026).

[26] Hyperledger Fabric, "Release v3.0.0" (release notes dated Sep. 17, 2024), GitHub. [Online]. Available: https://github.com/hyperledger/fabric/releases/tag/v3.0.0 (accessed Nov. 4, 2026).

[27] Hyperledger Fabric, "What's new in Hyperledger Fabric v3.x," Fabric documentation. [Online]. Available: https://hyperledger-fabric.readthedocs.io/en/latest/whatsnew.html (accessed Nov. 4, 2026).

[28] Hyperledger, "SmartBFT, internal/bft/util.go (computeQuorum), v1.0.2," GitHub. [Online]. Available: https://github.com/hyperledger/SmartBFT/blob/v1.0.2/internal/bft/util.go (accessed Nov. 4, 2026).

[29] Hyperledger Fabric, "protoutil/blockutils.go (BlockHeaderBytes, ComputeBlockDataHash)," GitHub. [Online]. Available: https://github.com/hyperledger/fabric/blob/main/protoutil/blockutils.go (accessed Nov. 4, 2026).

[30] Hyperledger, "fabric-protos, common/common.proto (BlockMetadataIndex)," GitHub. [Online]. Available: https://github.com/hyperledger/fabric-protos/blob/main/common/common.proto (accessed Nov. 4, 2026).

[31] Hyperledger, "fabric-chaincode-go, pkg/cid/cid.go," GitHub. [Online]. Available: https://github.com/hyperledger/fabric-chaincode-go/blob/main/pkg/cid/cid.go (accessed Nov. 4, 2026).

[32] Hyperledger, "fabric-contract-api-go, release v2.2.4 and go.mod," GitHub. [Online]. Available: https://github.com/hyperledger/fabric-contract-api-go/releases/tag/v2.2.4 (accessed Nov. 4, 2026).

[33] Hyperledger Fabric, "Endorsement policies – Setting key-level endorsement policies," Fabric documentation. [Online]. Available: https://hyperledger-fabric.readthedocs.io/en/latest/endorsement-policies.html (accessed Nov. 4, 2026).

[34] Hyperledger Fabric, "Private data," Fabric documentation. [Online]. Available: https://hyperledger-fabric.readthedocs.io/en/latest/private-data/private-data.html (accessed Nov. 4, 2026).

[35] Hyperledger Fabric, "What's New in Hyperledger Fabric v2.4 – Fabric Gateway," Fabric documentation (release-2.4). [Online]. Available: https://hyperledger-fabric.readthedocs.io/en/release-2.4/whatsnew.html (accessed Nov. 4, 2026).

[36] Hyperledger Fabric, "Read-Write set semantics," Fabric documentation. [Online]. Available: https://hyperledger-fabric.readthedocs.io/en/latest/readwrite.html (accessed Nov. 4, 2026).

[37] Hyperledger, "fabric-lib-go, bccsp/utils/ecdsa.go (IsLowS, ToLowS), v1.1.5," GitHub. [Online]. Available: https://github.com/hyperledger/fabric-lib-go/blob/v1.1.5/bccsp/utils/ecdsa.go (accessed Nov. 4, 2026).

[38] E. Androulaki *et al.*, "Hyperledger Fabric: A distributed operating system for permissioned blockchains," in *Proc. 13th EuroSys Conf.*, Porto, Portugal, Apr. 2018, pp. 1–15, doi: 10.1145/3190508.3190538.

[39] A. Barger, Y. Manevich, H. Meir, and Y. Tock, "A Byzantine fault-tolerant consensus library for Hyperledger Fabric," in *Proc. IEEE Int. Conf. Blockchain Cryptocurrency (ICBC)*, May 2021, pp. 1–9, doi: 10.1109/ICBC51069.2021.9461099.

[40] M. Castro and B. Liskov, "Practical Byzantine fault tolerance," in *Proc. 3rd USENIX Symp. Operating Systems Design and Implementation (OSDI)*, New Orleans, LA, USA, Feb. 1999, pp. 173–186.

[41] L. Lamport, R. Shostak, and M. Pease, "The Byzantine generals problem," *ACM Trans. Program. Lang. Syst.*, vol. 4, no. 3, pp. 382–401, Jul. 1982, doi: 10.1145/357172.357176.

[42] R. C. Merkle, "A digital signature based on a conventional encryption function," in *Advances in Cryptology – CRYPTO '87* (LNCS, vol. 293). Berlin, Germany: Springer, 1988, pp. 369–378, doi: 10.1007/3-540-48184-2_32.

[43] A. Shamir, "How to share a secret," *Commun. ACM*, vol. 22, no. 11, pp. 612–613, Nov. 1979, doi: 10.1145/359168.359176.

[44] National Institute of Standards and Technology, "Secure Hash Standard (SHS)," FIPS PUB 180-4, Aug. 2015, doi: 10.6028/NIST.FIPS.180-4.

[45] National Institute of Standards and Technology, "Digital Signature Standard (DSS)," FIPS PUB 186-5, Feb. 2023, doi: 10.6028/NIST.FIPS.186-5.

[46] E. Barker, "Recommendation for key management: Part 1 – General," NIST SP 800-57 Part 1 Rev. 5, May 2020, doi: 10.6028/NIST.SP.800-57pt1r5.

[47] K. Wüst and A. Gervais, "Do you need a blockchain?," in *Proc. Crypto Valley Conf. Blockchain Technology (CVCBT)*, Zug, Switzerland, Jun. 2018, pp. 45–54, doi: 10.1109/CVCBT.2018.00011.

[48] J. Benet, "IPFS – Content addressed, versioned, P2P file system," arXiv:1407.3561, Jul. 2014.

[49] OpenTimestamps, "OpenTimestamps: A timestamping proof standard." [Online]. Available: https://opentimestamps.org/ (accessed Nov. 4, 2026).

[50] T. P. Pedersen, "A threshold cryptosystem without a trusted party," in *Advances in Cryptology – EUROCRYPT '91* (LNCS, vol. 547). Berlin, Germany: Springer, 1991, pp. 522–526, doi: 10.1007/3-540-46416-6_47.

## Unverified / dropped

- **A7 PPR 2025 procedural day-counts. Not verified. Do not hard-code them as legal fact.** These are the minimum tender submission periods for OTM, the notification of intention to award / standstill period, the complaint/review windows and the performance-security deadline after NOA. The PPR 2025 text (bppa.gov.bd, apparently Bangla PDF "PPR2025.pdf", gazette 30/09/2025) could not be fetched and read in the time box. A bidding document confirms "within twenty-eight (28) days from issue of the Notification of Award" for performance security, but under **PPR 2008**. In the report, make these contract parameters configurable ("set per PPR 2025 Schedule X") or check the PPR 2025 PDF before submission.
- **A7 lotteries under the old ±10% / 5% caps.** No fetched source describes lotteries. Present them only as background if you have your own source.
- **A7 online tender-security payment via banks.** Search excerpts say CPTU signed MoUs with 42 banks (later "45 banks") for registration fees, tender document fees, tender security and performance security. The pages actually fetched mention only fees (2011: seven banks, Tk 5,000 registration / Tk 2,000 renewal). You can say "banks linked to e-GP collect e-GP payments", but no current bank count is verified.
- **A5 World Bank "70–80% of ADP" (2017 document ITM00184-P160758).** Seen only in a search excerpt and not fetched. Use BPPA [6] instead.
- **A9 ICT Act 2006.** Not verified from a primary text: Act No. 39 of 2006, s.5/s.6 legal recognition of electronic records/signatures, CCA under s.18, licensed CAs. bdlaws and the UNODC copy were blocked (403), cca.gov.bd had a TLS error, and Wikipedia's CCA page is self-contradictory (dates 1972/1973/2011). Secondary sources point to ss.5–7 and s.36 and name CAs such as BCC-CA, Dohatec, Mango Teleservices and Dataedge. Cite the Act generically and check bdlaws.minlaw.gov.bd before giving section numbers.
- **A10 Bangladesh Bank 2014 notice.** Not verified (Finextra 403). Only the 2017 and 2022 notices are verified. The FE Circular No. 24 number (2022) appears only in a search excerpt.
- **A13 iBAS++ EFT to suppliers.** EFT is documented for salaries. For contractors, only "bills paid online through iBAS++" is verified [20].
- **A2 PPA 2006 enactment date (6 July 2006).** Seen in a search excerpt only. Dropped.
- **B3 OECD *Preventing Corruption in Public Procurement* (2016).** Its existence and year show in search results only, and the OECD pages were blocked. Cite it only if you can open it yourself. [25] is partly verified on the same basis.
- **B4 ProZorro.** Optional and skipped for time.
- **TIB 2025 study period.** FE prints "(2012-2014)"; Views Bangladesh says 2012–2025. I used 2012–2025.
- **e-GP cumulative value as of Nov 2025.** The source prints "Tk10.29 lakh" with no unit, so it was dropped. Use the March 2024 BPPA value (Tk 822,598 crore) [7].
- **Note:** WebFetch automatically cached one PDF (the National Blockchain Strategy) under `~/.claude/projects/.../tool-results/`. I did not download any other files.
