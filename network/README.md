# network/ - Fabric network and IPFS (Phases 1-2, 5)

7 SmartBFT orderers, 6 peers, 8 Fabric CAs, CouchDB for the BPPA peer, channel `procurement`. All host ports are
bound to 127.0.0.1. Design and port/identity tables: `docs/IMPLEMENTATION_PLAN.md`.

## Prerequisites

- Docker access for your user (`sudo usermod -aG docker $USER`, log in again), Docker Compose v2.
- Fabric 3.1.5 binaries (`peer configtxgen cryptogen osnadmin discover`) and Fabric CA 1.5.22 `fabric-ca-client`
  in `~/fabric/fabric-samples/bin` (override with `FABRIC_SAMPLES=...`) or on `PATH`. `jq`, `openssl`.
- Peer config for the CLI: `$FABRIC_SAMPLES/config/core.yaml` (set by `setPeerEnv`).

## Use

```
./network.sh up        # crypto, genesis block, CAs, orderers, peers, CouchDB (random secrets -> .env.local)
./network.sh channel   # join orderers and peers, check discovery sees 6 peers
./network.sh enroll    # users.csv -> organizations/peerOrganizations/<domain>/users/<user>@<domain>/msp
./network.sh down      # remove containers, volumes, organizations/, channel-artifacts/, .env.local
python3 tests/static_check.py   # offline checks (no Docker, no Fabric binaries needed; needs PyYAML)
```

`deploy` and `smoke` are Phase 3 stubs. `source network/env.sh` gives `setPeerEnv <org> [user]`, `userMSP`, `osnList`.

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
chaincodes deployed without one; Phase 3 `deploy` passes it explicitly. The report's production design runs 2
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
