# ProcureChain-BD client portal and continuous deployment: design

Date: 2026-11-10. Status: draft for the owner's approval.

## 1. Intent

The owner (an MSc student) wants to show their teacher that ProcureChain-BD is a real, production-grade product, not a
set of scripts. The teacher will use it remotely, from their own PC, while the system runs on the owner's PC at home.
The teacher should go through a whole tender from start to end the way each real client would: every party logs in
separately, sees the work waiting for them and acts in the browser. Every action is a real transaction on the Fabric
network.

Alongside the portal, the project gets a production-style continuous deployment pipeline built from the owner's CD
template (`~/.claude/templates/cd`, docs `~/dotclaude/docs/CD.md`), so the owner can show that a merged change is
tested, built into immutable images and deployed automatically to a staging system (the home PC), with health checks
and automatic rollback, and that the same pipeline promotes to a production server later. "Scalable" is shown by the
architecture (stateless portal, per-organisation components, documented path to multiple hosts), not by running
several hosts now.

## 2. Goals

1. **Client portal**: a government-style web application (server-rendered, works without JavaScript, WCAG 2.2 AA)
   where each organisation and role has its own login and a **task inbox** of actions waiting for it.
2. **Complete journey in the UI**: every client-facing step of the life cycle is a page with a form, a confirmation
   page carrying the transaction ID, and an entry in the tender's audit trail:
   publish tender (PE officer) → seal and submit bid (bidder) → bid guarantee (bank) → close → opening approvals and
   opening shares (TOC members of LGED, BPPA, CAG, ACC, BCC) → reveal → evaluation (TEC chair) → award approval
   (HOPE) → standstill, optional complaint (losing bidder) and decision (review panel) → finalise award →
   performance security (bank) → milestone approvals (engineer, civil monitor) → payment (IBAS, automatic) →
   public record (public observer). Also: amend tender (PE), withdraw bid (bidder), debar bidder (BPPA registrar).
3. **Chaincode errors shown honestly**: a refused action shows the chaincode's reason in a GOV.UK-style error summary
   (e.g. "bids of tender X are confidential until it is opened").
4. **Public pages**: the existing public dashboard (tenders, flags, seal root, "Verify my bid") stays public without
   login.
5. **System page** (visible to every logged-in user and the public): deployed version (commit SHA, image digests,
   deploy time), links to the CI and CD runs that produced it, network health (orderers up of 7, peers in sync and
   their block heights, chaincode name, version and sequence), deployment history (current and previous).
6. **Continuous deployment** from the CD template: after CI passes on `main`, CD publishes immutable images to GHCR
   (tag = full commit SHA, deployed by `@sha256` digest), a self-hosted runner on the owner's PC deploys them to the
   `staging` environment, health check and smoke test run, failures roll back to the previous version. `production`
   is a manual promotion to a server that is documented but not provisioned.
7. **Remote access**: one HTTPS link for the teacher through a Cloudflare tunnel from the PC (outbound only, no
   router changes).
8. **Showcase kit**: `scripts/showcase.sh start|stop|status|link|reset` and `docs/DEMO_GUIDE.md` (10–20 minute walkthrough
   script, account sheet template, what to say at each step, plan B).

## 3. Non-goals

- Real government branding or emblems. The site says "ProcureChain-BD — demonstration system".
- Client-side key custody. The portal server holds each role's demo Fabric identity and signs on its behalf (a
  "custodial gateway"); the UI and docs say so plainly. Production would use per-user wallets / smart cards / HSM
  (documented in the scalability section, not built).
- Running several hosts or Kubernetes now. Provisioning the production server.
- Account self-registration, password reset by email, multi-factor authentication (documented as production items).
- Changing chaincode business rules.
- Mobile apps; real payments; real bank integration (the bank and IBAS stay simulators).

## 4. Anti-goals (failure even if it "works")

- The teacher gets stuck: a role logs in and cannot tell what to do next, or a deadline passes before a human can act.
- Anyone on the internet who finds the link can submit transactions (all non-public pages require login).
- Bid prices or bidder identities visible in the UI before the tender is opened to anyone the chaincode would not
  show them to.
- Secrets in the repository, in logs or in the URL; passwords stored in plain text.
- CI, `scripts/demo.sh` or the existing e2e tests break, or the report's claims stop being true.
- A deploy that leaves the showcase broken with no automatic way back.

## 5. Constraints

- Language and stack: Go (existing module `app/`), `html/template`, plain CSS, minimal plain JavaScript only as
  progressive enhancement (countdowns, inbox refresh). No Node toolchain. Strict CSP (`default-src 'self'`, no inline
  script or style), the existing security headers, CSRF tokens on every form, `SameSite=Strict` session cookies,
  `Secure` when served over HTTPS.
- Reuse `app/internal/fabric` (Session, SubmitIdempotent, ErrorMessage), `app/internal/sealed`,
  `app/internal/opening`, `app/internal/ipfs`, the oracle simulators (`app/cmd/pcbd-oracle`) and the existing portal
  (`app/cmd/pcbd-api`).
- The chaincode is unchanged except for the time scale (section 7.4).
- CI stays the only place code is tested; CD never runs tests (template rule). Branch protection keeps the six CI
  stages.
- The GitHub plan is Pro (student), so the private repo can use the `staging` and `production` environments with
  environment secrets. Required reviewers are not available; production is gated by manual promotion (template default).
- Downloads (`cloudflared`, GitHub Actions runner) need the owner's explicit approval at implementation time.

## 6. Approaches considered

| | Approach | Trade-off | Decision |
|---|---|---|---|
| UI-A | Extend the Go portal into a full server-rendered app | One binary and image, reuses the tested client, strictest security, government-site pattern (GOV.UK recommends server rendering + progressive enhancement); less "app-like" interactivity | **Chosen** ("most professional way, like a government site") |
| UI-B | React/TypeScript SPA + Go REST API | Modern feel; needs Node, second pipeline and image, about twice the UI work | Rejected |
| UI-C | Go API + no-build JS framework from a CDN | Relaxes CSP, runtime third-party scripts | Rejected |
| Roles-A | One login with a role switcher and guided checklist | Easiest to follow alone | Rejected |
| Roles-B | Separate login per organisation/role, with a task inbox each | Realistic client experience | **Chosen** |
| CD-A | Self-hosted runner on the PC deploys GHCR images to staging there | Outbound-only, honest "integrate now, scale later" | **Chosen** |
| CD-B | k3s + Helm on the PC | Best scaling demo, about 3x the work | Rejected |
| CD-C | Publish-only releases | Cheapest, nothing deploys | Rejected |

## 7. Design decisions

### 7.1 Accounts and sign-in

- One web account per role identity in `network/users.csv` that a client would use (PE officer, TEC chair, HOPE,
  engineer, five TOC members, two or more bidders, bank officer, BPPA registrar, review panel, civil monitor, CAG
  auditor). The account maps 1:1 to that Fabric identity; the portal signs with that identity's MSP material.
- Passwords are generated by `showcase.sh` at setup (random, 16+ characters), stored only as argon2id or bcrypt hashes
  in a 0600 file outside the repo (e.g. `~/.procurechain-showcase/accounts`), and printed once into a local account
  sheet the owner hands to the teacher. A `showcase.sh reset-passwords` command regenerates them.
- Login is rate-limited per account and per client address with temporary lockout; sessions are server-side or signed
  cookies with idle (30 min) and absolute (8 h) timeouts; logout invalidates the session.
- Each page header shows organisation, role and the account; every transaction confirmation shows the identity that
  signed it.

### 7.2 Task inbox

- The inbox is computed from ledger state and the role: e.g. a TOC member sees "Approve opening of T (closed at …)"
  once the tender is CLOSED and they have not approved; a bidder sees open tenders they can bid on and their
  pending reveal. Each item links to its action page and shows a live countdown to the relevant deadline.
- The portal keeps the tender index from chaincode events (as `pcbd-api` does today).

### 7.3 Simulated competitors and helpers

- A tender needs several bids. The bidder area (or a "demonstration controls" panel available to every logged-in
  account, clearly labelled) offers "Add simulated competing bids" that submits sealed bids from the other demo bidders
  with the bank guarantee, so the teacher can play one bidder.
- Background services that are automated in reality stay automated: IBAS pays on milestone approval (event driven),
  the bank oracle issues guarantees when the bank officer approves a request.

### 7.4 Time scale

- New build tag `showcasetime`: 1 rule day = 20 s (reveal window and skew grace scaled like `demotime`), so the
  7-day minimum tender period is about 2 minutes 20 seconds and the whole journey takes about 15–20 minutes. The
  showcase chaincode image is built with it and, like `demotime`, refuses to start unless an explicit
  `PCBD_ALLOW_SHOWCASETIME=1` is set. CI runs the chaincode unit tests with this tag too (via `.ci/config`
  `EXTRA_BUILD_TAGS`).
- Every deadline on screen has a countdown; actions that would be refused because a deadline has not passed say when
  they become available.

### 7.5 Sealed bids and opening shares (custodial)

- The bidder's "Seal and submit" page takes the price in a form field (never in a URL), seals the package server-side
  as that bidder (existing `sealed` package + IPFS), stores the salt in that bidder's server-side secret store, and
  submits the commitment. "Reveal" uses the stored salt.
- Opening shares are dealt at publication by the BPPA registrar flow (as in `demo.sh`), stored per holder on the
  server; each TOC member's "Provide opening share" page produces their partial decryption.
- The UI states on these pages that keys and salts are held by the demo server.

### 7.6 Deployment units (CD)

- Images published per commit to GHCR: `portal` (pcbd-api with the web UI), `chaincode` (CCaaS, `showcasetime`
  build for staging; production build for production), `oracle` (pcbd-oracle). The Fabric network itself (orderers,
  peers, CAs, IPFS) is long-lived infrastructure created once by `showcase.sh start`, not by CD.
- `.cd/deploy.sh` (template hook) runs on the self-hosted runner labelled for staging: pull by digest; upgrade the
  chaincode in place (new package whose label includes the image digest, next sequence, approvals and commit via
  `network/scripts/deploy-cc.sh`) so the ledger survives; restart the portal and oracle containers on the new digests;
  health check (`/healthz` of the portal + a ledger read); `.cd/smoke.sh` (login page 200, public tender list 200,
  System page shows the new SHA). On failure: redeploy the previous digests (recorded in a state file on the PC) and
  fail the run.
- The template hard-codes `runs-on: ubuntu-latest`; add a `.cd/config` setting (e.g. `DEPLOY_RUNNER=self-hosted,procurechain-staging`)
  in the reusable template (`~/dotclaude`) and use it in the project, rather than diverging the project copy.
- Runner safety: runner registered to this private repo only, runs as a dedicated local user in the `docker` group
  (which is root-equivalent: documented), only the CD deploy job targets its labels; CI never runs on it.

### 7.7 Remote access

- `cloudflared` quick tunnel to the portal (HTTPS link, no account) by default; a named tunnel with a stable hostname is
  documented as the upgrade. The portal listens on 127.0.0.1 only; the tunnel is the only way in. The link changes
  each time the quick tunnel restarts; `showcase.sh link` prints the current one.

### 7.8 Scalability story (documented, partly shown)

- Portal: stateless apart from sessions → several instances behind a load balancer with a shared session store.
- Each organisation's components (CA, peer, orderer, CCaaS) already run as separate containers with their own keys
  (per-org bootstrap, D3) → one host per organisation; Kubernetes/Helm as the next step.
- BFT ordering tolerates 2 of 7 faulty orderers (shown live with `docker stop`); measured throughput in
  `perf/results/summary.md`.
- Production identity: per-user certificates on smart cards/HSM instead of the custodial gateway.

## 8. Testing

- Handler unit tests with the fake ledger (existing pattern in `app/cmd/pcbd-api`): auth, CSRF, lockout, inbox
  computation per role, every form's validation and error summary, no bid data before OPENED.
- An integration test (`//go:build integration`, live network in CI) that drives the whole journey through HTTP as
  the separate accounts (login → forms → confirmations) and asserts the final state (CONTRACTED, PAID, flags).
- Accessibility: semantic HTML, labels, focus order, error summaries, colour contrast; an automated HTML/a11y check
  if it runs without Node, otherwise a checklist in the PR.
- Security: code review + security review before merge (as for every PR), gosec/govulncheck in CI.

## 9. Left to the builder

Page layouts and styling (government-style, plain and accessible), exact routes and template structure, session store
implementation, password hash choice (argon2id preferred, bcrypt acceptable), how the inbox is queried efficiently,
smoke test details, the order the work is split into PRs.

## 10. Calls made after the builder check (owner to confirm while reading)

1. **CD template extended, not forked.** The reusable template in `~/dotclaude` gains two generic settings in
   `.cd/config`: `DEPLOY_RUNNER` (runner labels for the deploy job; default `ubuntu-latest`) and `IMAGES` (list of
   `name=Dockerfile:context` entries; default the single `DOCKERFILE`/`DOCKER_CONTEXT`). The publish job builds and pushes
   each image; `.cd/deploy.sh` receives every image digest (`IMAGE_REF_<NAME>`). Build and publish stay on GitHub-hosted
   runners; only the deploy job runs on the PC. The SSH path (`remote.sh`) is unused for staging here. The template
   change is committed in `~/dotclaude` and documented in `docs/CD.md`; the project copy stays identical to the template.
2. **Staging always runs the `showcasetime` chaincode.** Deploys upgrade code only; they never migrate ledger state.
   Chaincode changes must stay backward compatible with stored records (the existing `schemaVersion` check enforces it);
   a breaking change is deployed with `showcase.sh reset` (new network, new ledger), documented in the guide. Tenders in
   flight keep their stored deadlines, which are absolute timestamps, so an upgrade does not move them.
3. **Rollback per failing component.** If the portal or oracle fails its health check, only those containers go back
   to their previous digests. Only if the chaincode fails is it rolled back, by committing the previous package at the
   next sequence number (Fabric sequences only increase; that is expected and recorded in the System page history).
4. **Custodial state lives in one directory outside the repo**, `~/.procurechain-showcase/state/` (mode 0700, files
   0600), mounted into the portal container: bidder salts and secret stores, opening shares, sessions, account hashes,
   deployment history. It survives restarts and CD redeploys and is wiped only by `showcase.sh reset`. The MSP material
   of the demo identities is mounted read-only from `network/organizations`. Threat model in the docs: whoever controls
   the portal host controls every demo identity, which is why production replaces the custodial gateway with per-user keys.
5. **Reads use the logged-in user's own identity** (through that organisation's peer), so the chaincode alone decides
   what each user may see before opening; the portal never widens it. Public pages keep reading as `civil/public`. The
   inbox is computed from the event-built tender index plus reads as that user; a chaincode refusal on a read means
   "nothing to show", never an error page.
6. **Accounts** (Fabric identity → login): `lged/pe1` PE officer, `lged/tec1` TEC chair, `lged/hope1` HOPE, `lged/eng1`
   engineer, TOC members `lged/toc1`, `bppa/toc-bppa`, `cag/toc-cag`, `acc/toc-acc`, `bcc/toc-bcc`, bidders
   `bppa/bidder1` and `bppa/bidder2` (the teacher plays one, a second for complaints), `bb/bank1` bank officer,
   `bppa/registrar1` BPPA registrar, `bppa/panel1` review panel, `civil/monitor1` civil monitor, `cag/auditor1` CAG
   auditor. No login for the public pages. `bppa/bidder3..5` are used only for simulated competitors.
7. **Simulated competitors are fully automatic**: "Add simulated competing bids" seals and submits bids for
   bidder3..5 and has the bank simulator record their guarantees without UI steps, and is refused once the tender's
   closing time has passed. The teacher's own bid still needs the bank officer's approval in the bank login, so that
   step stays part of the journey.
8. **Login (with rate limit and lockout) is the gate**; the tunnel adds no extra layer by default. Cloudflare Access
   (email one-time code, needs a Cloudflare account and domain) is documented as the stronger option.
