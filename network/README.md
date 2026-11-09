# network/ - Fabric network and IPFS (Phases 1-2, 5)

7 SmartBFT orderers, 6 peers, 8 Fabric CAs, CouchDB for the BPPA peer, channel `procurement`. All host ports are
bound to 127.0.0.1. Design and port/identity tables: `docs/IMPLEMENTATION_PLAN.md`.

## Prerequisites

- Docker access for your user (`sudo usermod -aG docker $USER`, log in again), Docker Compose v2.
- Fabric 3.1.5 binaries (`peer configtxgen osnadmin discover`) and Fabric CA 1.5.22 `fabric-ca-client`
  in `~/fabric/fabric-samples/bin` (override with `FABRIC_SAMPLES=...`) or on `PATH`. `jq`, `openssl`.
- Peer config for the CLI: `$FABRIC_SAMPLES/config/core.yaml` (set by `setPeerEnv`).

## Use

```
./network.sh up        # crypto, genesis block, CAs, orderers, peers, CouchDB (random secrets -> .env.local)
./network.sh channel   # join orderers and peers, check discovery sees 6 peers
./network.sh enroll    # users.csv -> organizations/peerOrganizations/<domain>/users/<user>@<domain>/msp
./network.sh reenroll [org/user]   # renew enrollment certificates
./network.sh backup <dir>          # archive keys, secrets and volumes (nodes stopped)
./network.sh down      # remove containers, volumes, organizations/, channel-artifacts/, .env.local
python3 tests/static_check.py   # offline checks (no Docker, no Fabric binaries needed; needs PyYAML)
```

`./network.sh deploy [demo]` builds the CCaaS image (`demo` = 1 day = 5 s), packages it with mutual-TLS `connection.json` (per-org private CA in `organizations/ccaas-tls/<org>/`), installs and approves on all 6 peers, commits with `--signature-policy "AND('BPPAMSP.peer','BCCMSP.peer')"` (committed by BPPA, CAG, ACC, BCC, LGED) and starts the six `procurechain-ccaas-<org>` containers; re-runs are idempotent. `./network.sh smoke` runs the peer-CLI checks (about 75 s), including key-level policy enforcement on real peers. `source network/env.sh` gives `setPeerEnv <org> [user]`, `userMSP`, `osnList`.

## Secrets and pins

- Versions are pinned in `versions.env` (Fabric 3.1.5, CA 1.5.22, CouchDB 3.3.3, Kubo v0.32.1, alpine 3.20.3).
- `.env.local` (CouchDB and CA admin credentials, random, mode 600), `organizations/` (keys, per-user enrollment
  secrets in `fabric-ca-secrets/users.csv`) and `channel-artifacts/` are generated and gitignored.
  `env.local.example` is the committed template.

## Fabric CA hardening

`scripts/crypto.sh` writes a per-CA `fabric-ca-server-config.yaml` (mode 600, under `organizations/`, mounted read-only)
holding the bootstrap admin from `.env.local`; no password appears in `command:`, `environment:` or argv. The
bootstrap registrar may only register `client` identities with the `role`/`bidderId` attributes (no revoke, CRL,
intermediate CA or affiliation management); default max enrollments is 1. The client URL travels in an environment
variable and `fabric-ca-client-config.yaml` is deleted when `enroll.sh` exits.

Rotating a CA bootstrap password (or any `.env.local` secret) needs `./network.sh down` and `up`: the CA keeps its
database in a volume and the credentials are baked into the generated CA config.

## Endorsement policy trade-off

The channel `Endorsement`/`LifecycleEndorsement` policy is `AND(BPPA, CAG, ACC, OutOf(2, BCC, LGED))`, five of the
eight organisations as in report 5.4 (the Civil observer and the peerless bb/finance cannot endorse). With one peer
per org on the laptop, chaincode lifecycle changes need all five non-observer peer orgs online. Normal transactions
follow the chaincode definition's own `--signature-policy` (BPPA AND BCC), so the channel default only applies to
chaincodes deployed without one; `deploy` passes it explicitly. The report's production design runs 2
peers per org.

## IPFS (Kubo, Phase 5)

`./network.sh up` also starts `compose/compose-ipfs.yaml`: one Kubo node (`ipfs/kubo:${KUBO_VERSION}`, pinned in
`versions.env`) with its RPC API on `127.0.0.1:5001` only (no public gateway, no swarm port). Encrypted bid packages
and tender documents are added there by `pcbd` (`PCBD_IPFS_API` overrides the address); only their CIDs go on chain.

- The container is deliberately not on the `pcbd` Docker network: the Kubo RPC has no authentication and can
  reconfigure the node, so peers and chaincode must not reach it. It runs `--offline` (no DHT, no public peers),
  so CIDs of sealed bids are not announced; a production deployment would use a private swarm between the
  institutions' nodes (swarm key) and pin each package on at least two of them.
- Data lives in the volume `ipfs-data`; `./network.sh down` removes it (a re-run of the demo starts empty).
- Check by hand: `curl -s -X POST http://127.0.0.1:5001/api/v0/version` (Kubo accepts POST only).
- Not yet run: this machine has no Docker access. The image's entrypoint is replaced (to bind the API inside the
  container and keep the gateway on loopback); verify with `docker logs ipfs.pcbd.bd` that the daemon says
  `API server listening on /ip4/0.0.0.0/tcp/5001` and that the healthcheck turns healthy.

## Sealed bids: hand-out procedure and known limits

- Opening key: 3-of-5 among `lged/toc1`, `bppa/toc-bppa`, `cag/toc-cag`, `acc/toc-acc`, `bcc/toc-bcc` (decision D1). No
  organisation may hold t-1 or more shares, so the PE plus any one ally (2 shares) falls short and opening needs three
  organisations; the chaincode separately requires approvals from three organisations, at most one from the PE.
- Dealer: `pcbd opening keygen` is a dealer split. The dealer briefly holds the whole key, so run it on a neutral
  organisation's machine (the demo uses `bppa/registrar1`), never the PE's. It writes `public.json` (and prints its
  SHA-256) plus one `<org>-<user>.share.json` per holder, all 0600 in a 0700 directory. Hand each share to its holder
  over a protected channel, give `public.json` to the PE for `pcbd tender doc`, then shred the dealer's copies
  (`shred -u opening-shares/<tender>/*`). A DKG (plan Task 11.5) removes the dealer.
- Key authenticity: the trust anchor is the hash BPPA registers on chain, not the PE-written tender document. After
  publication the BPPA registrar runs `pcbd opening register --tender T --pub public.json`
  (`RegisterOpeningKey`; write-once, key policy BPPA AND CAG, so the PE cannot change it and `AmendTender` cannot
  touch it). `SubmitBid` is rejected until a key is registered. `bid seal` and `opening reveal` take `--doc-cid`,
  fetch the tender document, check its SHA-256 against the on-chain `docHash`, take the key inside it and require
  its hash to equal the registered one (`--pub`, if given, must match too).
- Canonical form: the hash is SHA-256 of `opening.CanonicalBytes`, i.e. the indented JSON of the public key
  struct in field order, which is exactly the bytes `keygen` writes to `public.json` and the hash it prints. The key
  embedded in the tender document is parsed and re-encoded to the same bytes, so whitespace in the document does not
  matter. Holder names must be lowercase `org/user` with a known org (no case or whitespace aliases).
- Known limit, accepted: nothing proves that an uploaded package encrypts the committed price. A bidder could commit
  honestly but upload a garbage package, so the committee cannot decrypt and the bidder decides whether to reveal
  (last look). Mitigation: the bid-security forfeiture rules for an unrevealed bid; future work: verifiable
  encryption or a NIZK that the package matches the commitment. Likewise a malicious holder's wrong partial is not
  attributed (GCM rejects the result). No chaincode change in this phase.
- Ciphertext length is padded to 256-byte blocks so it does not reveal the price's digit count.

## Healthchecks

Each check runs `wget --no-check-certificate https://127.0.0.1:<port>/healthz` (CA: `/cainfo`) if `wget` exists in the
image, else `nc -z` on the port (a plain port check, so weaker). After pulling the images, verify what each image offers:
`docker run --rm --entrypoint sh hyperledger/fabric-peer:3.1.5 -c 'command -v wget nc'` (same for fabric-orderer,
fabric-ca and ipfs/kubo; the Kubo check is a POST to `/api/v0/version`), and later `docker inspect --format '{{.State.Health.Status}}' peer0.bppa.pcbd.bd`.

## TLS

TLS on every listener: orderers, peers, operations endpoints and the Fabric CA servers (their server certificate is
issued by the same organisation's TLS CA). Mutual TLS on orderer-to-orderer traffic and on the orderer admin
(osnadmin) endpoint, which accepts only the orderer organisation's Admin TLS client certificate. Peer gRPC is
server-TLS only (clients authenticate with signed proposals); CouchDB is unpublished and credential-protected
because Fabric's CouchDB client does not speak TLS.

## Chaincode-as-a-service (one container per peer org)

`deploy [demo|real]` runs six containers `procurechain-ccaas-<org>`, each with its own private TLS CA, server key and
peer client certificate (`organizations/ccaas-tls/<org>/`), and one package per org whose `connection.json` points at
that org's container only. A peer operator therefore holds no key that works against another org's container.
The package label is `procurechain_<version>_<demo|real>_<image id>`: the package ID changes whenever the code (image)
changes, and `deploy` then commits sequence+1. The image is built once per source hash, so redeploying unchanged code
keeps the sequence. A `demo` deploy is refused if any approving org's package label says `real`; it also fails closed when an approval
cannot be read. Definitions committed before the mode was put in the label are not detected (no `_real_` in the label).
The chaincode itself refuses to start a demotime build unless `PCBD_ALLOW_DEMOTIME=1` (set by `deploy demo` only). There is no
default image in `compose-cc.yaml`. The CCaaS CA keys are deleted after signing; the certificates last 3 years
(`cert_expiry_check` warns 30 days ahead), then delete `organizations/ccaas-tls/` and redeploy.

## Operations

- Expiry: `deploy` and `smoke` scan every certificate under `organizations/`; they warn under 30 days and fail on an
  expired one. Users renew with `./network.sh reenroll [org/user]` (fabric-ca-client reenroll with the current
  certificate; new key, same attributes, checked before the MSP is swapped). Reenroll does NOT revoke the old
  certificate (no revocation by design): it stays valid until it expires. For BIDDER users the command then calls
  `UpdateBidderCert` as `bppa/registrar1` (the fingerprint is bound on chain); if that fails (chaincode not deployed,
  or the bidder has a committed bid on an open tender) it prints the exact call a BPPA registrar must make. org-bootstrap node/TLS/Admin certificates (10 years) and the CCaaS certificates
  have no reenroll path: re-issue and restart the node.
- Operations endpoints (`:9443`, not published) require a client certificate from the node's TLS CA (orderers: any
  orderer TLS CA); the compose healthchecks only test the port.
- Memory: each CCaaS container is capped at 256m (`MEM_CC`, 6 x 256m); the CI profile lowers it to 128m.
- Containers: `cap_drop: ALL` (peers, orderers, CAs keep only `DAC_OVERRIDE` to read the 0600 host-owned keys),
  `no-new-privileges`, read-only root filesystem with tmpfs `/tmp`; CouchDB keeps the five capabilities its entrypoint
  needs. Images are pinned `tag@sha256` in `versions.env`.
- Backup: `./network.sh backup <dir>` (stop the nodes first) archives `organizations/` (MSPs, TLS, CCaaS TLS,
  `fabric-ca-secrets/`), `.env.local`, `channel-artifacts/` and the volumes: peer ledgers, orderer WALs, CA databases,
  CouchDB, IPFS. Opening-key shares (`opening-shares/`) are held by the TOC members and are not included. Keep the
  archive encrypted and off the host.
- Restore: `./network.sh down` is destructive, so on a clean host create the volumes with the same names
  (`docker volume create pcbd-net_peer0.bppa.pcbd.bd`, ...), unpack each `vol-*.tar.gz` into its volume
  (`docker run --rm -v <vol>:/v -v <dir>:/in --entrypoint tar couchdb:<ver> -C /v -xzf /in/vol-<vol>.tar.gz`), unpack
  `files.tar.gz` into `network/`, then `docker compose ... up -d` (skip `crypto.sh`; `organizations/` already exists).

## Bid privacy on the channel (D2)

BPPA's plain clients are the bidders, so BPPAMSP Readers are `peer` and `admin` only. That removes bidders from the
channel Readers, which gate block delivery at the orderers and the qscc/event/ChaincodeEvents ACLs at the peers
(`configtx.yaml`, `Application.ACLs`). Bidders keep Writers (propose, broadcast), and `gateway/CommitStatus` (the SDK/gateway way to wait for a commit). `event/FilteredBlock` stays on Readers (it would leak bid counts and timing), so the peer CLI cannot `--waitForEvent` as a BPPA client; `smoke.sh` polls the admin's block height for those invokes.
`smoke` checks that `bppa/bidder1` is refused by both qscc and the orderer, and that the BPPA admin is not. The IBAS and
bank oracles (FinanceMSP, BankOracleMSP) are unaffected. Residual: members of the other orgs (for example LGED, as
PE) can still read blocks; hiding bid identities from them relies on the chaincode-side restrictions.

## Per-org key bootstrap and production deployment

`scripts/org-bootstrap.sh <org>` replaces cryptogen. Each org runs it on its own host: openssl (ECDSA P-256, SHA-256)
creates the org's signing root CA and TLS root CA (peer org, plus the `ord-<org>` orderer org for the seven orderer
orgs), its peer/orderer node identity, Admin and the Fabric CA server TLS cert, in the cryptogen directory layout
under `organizations/` (private keys mode 600, never leave the host). The CA server signs with that root CA key.
Only public material goes to `exchange/<org>/`: `msp/` (cacerts, tlscacerts, `config.yaml` NodeOUs), the CA and TLS CA
certs, and the orderer consenter certs. The script fails if a private key or a non-chaining cert is found there.

- Single-host demo: `crypto.sh` runs the script for all 15 orgs, builds the orderer TLS CA bundle from `exchange/`
  and runs `configtxgen`. `configtx.yaml` reads only `exchange/<org>/...`.
- Production: each org sends its `exchange/<org>/` to the operator who runs `configtxgen` (any one party; it holds no
  private keys but is a trust anchor: it could swap a root, so every org checks its root CA and TLS CA SHA-256
  fingerprints out of band before signing the channel config, and the operator re-runs the chain checks on each drop
  and rejects files outside that org's own domains) and every orderer org starts its node from its own
  `organizations/` tree. `exchange/` is gitignored.
- HSM (production path, not built): keep the CA, node and Admin keys in an HSM and set the Fabric BCCSP `PKCS11`
  provider on peers, orderers and the CA server; `org-bootstrap.sh` would then request a CSR from the HSM key
  instead of calling `openssl genpkey`.
- Not done: an offline root with an intermediate per org (the CA server uses the org root CA key directly).
