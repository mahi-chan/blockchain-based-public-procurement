# Demo guide: ProcureChain-BD client portal

For the teacher's walk-through (15-20 minutes). Everything runs on one PC: 7 BFT orderers, 6 peers, IPFS, the portal
and two oracles (bank, IBAS). The teacher opens one HTTPS link; each role signs in with its own account and every
click is a real Fabric transaction. Time is accelerated: 1 rule day = 20 s (`showcasetime` build).

## 1. Before the session

```
scripts/showcase.sh start      # first start: network, chaincode, accounts, images, portal, tunnel (about 6 min); needs cloudflared
scripts/showcase.sh status     # orderers 7 of 7, peers 6 of 6, portal/bank/ibas up, healthz ok, tunnel URL
scripts/showcase.sh link       # prints the current https://<random>.trycloudflare.com URL
```

- `start` refuses to run when `cloudflared` is missing and prints where to get it. Nothing is downloaded by the
  scripts; installing it is the owner's decision (verify the published checksum).
- The quick-tunnel URL **changes on every start** of the tunnel. Send the link only after `link` printed it, and
  re-send it if you stopped and started again.
- The tunnel is outbound-only and the portal listens on 127.0.0.1 only. The login (rate limit, lockout, 30 min idle /
  8 h absolute timeout) is the gate. Stronger, optional: put **Cloudflare Access** (email one-time code; needs a
  Cloudflare account and a domain with a named tunnel) in front of the tunnel; see `docs/DEPLOYMENT.md`.
- Accounts: `start` generates random 20-character passwords once and writes the sheet to
  `~/.procurechain-showcase/account-sheet.txt` (mode 0600). Print it or hand it over privately; it is never in the
  repo, logs or commits. Only argon2id hashes are stored by the portal. Lost it: `scripts/showcase.sh reset-passwords`.
- One browser is enough: sign out and in as the next role (Sign out is in the page header), or use a private window.

## 2. Walk-through (about 15 minutes)

T is a tender you create. All times are showcase times. Replace T by the ID the portal shows after publishing.
Each confirmation page shows the transaction ID(s) and the signing identity; the **Audit trail** link on a tender
page lists every event with its transaction ID, also for signed-out visitors.

| Min | Account | Page and action | Say | You see |
|---|---|---|---|---|
| 0 | none | `/` public dashboard, `/system` | Anyone can read the public record; the network is 7 orderers (BFT) and 6 peers | Tender list, "Orderers: 7 of 7 up", version and commit |
| 1 | `lged/pe1` PE officer | Inbox, "Publish a new tender": title, method RFQ, estimate, bid security, minimum bidders 3, period 10 days (default) | The estimate is committed as a hash; the opening key is split 3-of-5 among the opening committee | Confirmation with tx ID; the tender in the inbox |
| 2 | `bppa/registrar1` registrar | "Anchor the opening key" | A neutral registrar pins the key hash on the ledger; bidders trust that, not the PE | Tx ID |
| 2 | `bppa/bidder1` | "Submit a sealed bid", price in whole BDT; then "Ask your bank for the bid guarantee" | The price is sealed (commitment + encrypted package in IPFS); nobody, including the PE, can read it. The portal holds the salt (custodial gateway) | Confirmation; submitting twice shows "You already submitted a bid" |
| 3 | `bppa/bidder2` (private window) | Same two steps with a different price | Second real competitor | Same |
| 3 | `lged/pe1` | "Add simulated competing bids" (in the inbox and on the tender page; only the PE has it) | Three simulated competitors B003-B005 (95/104/109 % of the estimate) make the field realistic; only the PE adds them | Three bids and their guarantees recorded |
| 4 | `bb/bank1` bank officer | "Approve bid guarantee for B001", then for B002 | The bank oracle attests the guarantee; no tx ID is returned, the audit trail has it | Confirmation with oracle reference |
| 5 | any bidder / `civil/monitor1` | Tender page before closing | Sealed bids are invisible before opening (no prices anywhere) | Only the bid count |
| 4-5 | `lged/pe1` | "Close bidding" (appears 30 s before closing; closing is 3 min 20 s + 30 s after publishing) | The chaincode refuses early closing | Status CLOSED |
| 6 | the five `toc` accounts: `lged/toc1`, `bppa/toc-bppa`, `cag/toc-cag`, `acc/toc-acc`, `bcc/toc-bcc` | "Approve the opening" (3 of 5 needed; opening time is 20 s after closing) | Five organisations, three must agree | Tender OPENED |
| 7 | three TOC accounts | "Provide your opening share" | Threshold decryption: three shares reveal the simulated bids; the portal cannot do it alone | Third share reveals B003-B005 |
| 8 | `bppa/bidder1`, `bppa/bidder2` | "Reveal your bid" (reveal window 10 min) | Bidders reveal their **own** bids; the stored salt is checked first so a wrong reveal cannot happen | Confirmation |
| 9 | `lged/tec1` TEC chair | "Finalise the evaluation": payment schedule, non-responsive list (optional) | The lowest responsive bid wins; the estimate is opened and compared with the commitment | Award proposed, red flags if any |
| 10 | `lged/hope1` HOPE | "Approve the award" | Standstill of 7 days (2 min 20 s) starts | Status under standstill |
| 10 | a losing bidder | "File a complaint (optional)" with grounds | Grounds are kept by the portal; only their hash is on the ledger | Complaint open |
| 11 | `bppa/panel1` review panel | "Decide a complaint": DISMISSED, reasons | The panel decides; the PE cannot finalise while a complaint is open | Complaint closed |
| 12 | `lged/pe1` | "Finalise the award" (after the standstill) | Award is final, contract starts | Status AWARDED |
| 13 | `bb/bank1` | "Issue the performance security" (default 10 %) | Second oracle step | Confirmation |
| 14 | `lged/eng1` engineer | "Approve milestone 1": evidence text | First of two approvers records the evidence hash | Tx ID |
| 15 | `civil/monitor1` | "Approve milestone 1" | The second approver **sees the first's evidence** and confirms the same evidence; two different roles, two organisations | Payment released by the IBAS oracle automatically |
| 16 | `bppa/registrar1` | "Debar a bidder" B005 (optional) | Sanctions are on-chain too | Confirmation |
| 17 | `cag/auditor1`, or signed out | Audit trail of T | Everything above, with transaction IDs, readable by auditors and the public; the estimate is shown only after evaluation | Full event list |

## 3. Account sheet template

Generated by `start`; do not edit by hand. Layout:

| Organisation | Role | Username | Password | Signs as |
|---|---|---|---|---|
| LGED | Procuring entity officer | pe1 | (20 characters) | lged/pe1 |
| ... one row per account: tec1, hope1, eng1, toc1, toc-bppa, toc-cag, toc-acc, toc-bcc, bidder1, bidder2, bank1, registrar1, panel1, monitor1, auditor1 | | | | |

Sixteen accounts can sign in (bidder3-5 exist only as simulated competitors). Say it plainly to the teacher: **"Keys
and salts for this step are held by the demonstration server (custodial gateway)."** In production each user would hold
their own key on a smart card or HSM and sign in the browser or a wallet; the portal would only relay.

## 4. Talking points

- **Custodial gateway**: why the demo does it (one link, sixteen roles) and why production would not (smart cards, HSM).
- **BFT live**: `docker stop orderer.ord-acc.pcbd.bd orderer.ord-bcc.pcbd.bd`, reload `/system`: "Orderers: 5 of 7 up",
  and a new action still commits (SmartBFT tolerates 2 of 7). Bring them back: `docker start` the same two.
- **CD**: merge to main, CI, CD run, then `/system` shows the commit SHA, image digests and the history of
  deployments including any rollback (per component). Deploys never wipe ledger state.
- **Privacy and integrity**: sealed bids, threshold opening, trust anchor for the key, estimate commitment.

## 5. Plan B

- **Tunnel down or URL stale**: `scripts/showcase.sh link` prints the current URL. If that link is dead, run
  `scripts/showcase.sh stop` and `scripts/showcase.sh start` for a fresh tunnel and URL; or screen share of
  `http://127.0.0.1:8090`.
- **Network broken**: `scripts/showcase.sh reset --yes && scripts/showcase.sh start` (about 6 min; this deletes the
  ledger and all accounts, so hand out the new sheet). Without `--yes` it asks you to type `RESET`.
- **Last resort**: show the recorded output of `scripts/demo.sh` (CLI version of the same journey).

## 6. After the session

```
scripts/showcase.sh reset-passwords   # invalidates the sheet the teacher saw; prints the new sheet path
scripts/showcase.sh stop              # tunnel, portal and network stop; ledger and state are kept
```
