# network/ - Fabric network (Phases 1-2)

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

## TLS

TLS on every listener: orderers, peers, operations endpoints and the Fabric CA servers (their server certificate is
issued by the same organisation's TLS CA). Mutual TLS on orderer-to-orderer traffic and on the orderer admin
(osnadmin) endpoint, which accepts only the orderer organisation's Admin TLS client certificate. Peer gRPC is
server-TLS only (clients authenticate with signed proposals); CouchDB is unpublished and credential-protected
because Fabric's CouchDB client does not speak TLS.
