# Deployment (CD)

## Pipeline

```
push to main -> CI (6 stages, GitHub-hosted) green
   -> cd.yml: prepare -> publish (GitHub-hosted: build 4 images, push ghcr.io/mahi-chan/assignment/<name>:<sha>)
        images: portal, oracle, chaincode, chaincode-showcase (Dockerfile target "showcase")
   -> deploy.yml, environment "staging", runner labels [self-hosted, procurechain-staging]  (the home PC)
        .cd/deploy.sh: login ghcr -> pull by @sha256 digest -> chaincode (deploy-cc.sh, CC_IMAGE_REF)
        -> portal + oracles (docker compose, deploy/showcase-compose.yaml) -> /healthz -> .cd/smoke.sh
        failure -> per-component rollback -> $STATE_DIR/deploy/history.json (shown on the portal System page)
   -> production: documented, NOT provisioned. .cd/deploy.sh refuses ENVIRONMENT=production.
```

Staging always runs the `showcasetime` chaincode (1 rule day = 20 s). Deploys never migrate or wipe ledger state.
Images are deployed only by `@sha256:` digest, never by tag. The bank oracle runs with `--perf-endorsers lged,bppa,cag`.

## Environments

- `staging`: variable `APP_URL=http://127.0.0.1:8090`. Secrets: none needed beyond the automatic `GITHUB_TOKEN`.
- `production`: documented only. Promotion would be manual (`project.py promote assignment <sha>`); no host exists.

## One-time manual setup (owner only; nothing here is done by a script or by Claude)

1. **Dedicated user.** Create a local user `procurechain` that owns the showcase (network checkout, state dir
   `~/.procurechain-showcase`). Add it to the `docker` group. Be clear about the cost: docker-group membership is
   root-equivalent on that PC. Run `scripts/showcase.sh start` once as that user; it writes
   `~/.procurechain-showcase/showcase.env` (NETWORK_DIR, STATE_DIR, COMPOSE_FILE, SHOWCASE_UID, SHOWCASE_GID), which
   `.cd/deploy.sh` reads. Fabric binaries (`peer`) must be on that user's PATH; so must `jq`, `curl`, `docker compose`.
2. **Runner download, only after you approve it.** Get the GitHub Actions runner release from the repository's
   Settings > Actions > Runners > New self-hosted runner page and verify the published SHA-256 before unpacking.
3. **Register** (repository-level runner; the repo is private, only the CD deploy job targets these labels, CI uses
   GitHub-hosted runners):
   `./config.sh --url https://github.com/mahi-chan/assignment --labels procurechain-staging --name procurechain-pc`
4. **Service.** `sudo ./svc.sh install procurechain && sudo ./svc.sh start`.
5. **Environments.** Create `staging` (and `production`) with `project.py` or
   `gh api -X PUT repos/mahi-chan/assignment/environments/staging`; set the staging variable
   `APP_URL=http://127.0.0.1:8090`.
6. Optional: the stronger access gate for the public tunnel is Cloudflare Access (spec section 10.8) in front of the
   quick tunnel.

A self-hosted runner executes workflow code on your PC: keep the repository private and restrict who can push.

## Rollback

- Automatic: `.cd/deploy.sh` rolls back only the failing component. Portal or smoke failure with the ledger healthy puts
  the previous portal and oracle images back. A ledger-unavailable health answer after a chaincode change redeploys the
  previous chaincode image, which Fabric commits at the next sequence (sequences only increase). With no previous
  deployment nothing is rolled back and the result is `failed`. The script exits 1 in every failure case.
- By hand: `project.py deploy assignment staging <older sha>` (any tested version can be redeployed).
- A breaking chaincode change (a changed data layout) cannot be rolled out over existing ledger state: it needs
  `showcase.sh reset` (spec section 10.2), which wipes the showcase ledger. Deploys never do that.

## Trust notes

- `$STATE_DIR/deploy` is mounted read-only into the portal; `.cd/deploy.sh` also ignores any history ref that is not
  `ghcr.io/...@sha256:<digest>` when choosing rollback targets.
- The portal container mounts all of `network/organizations` read-only: the custodial gateway holds every demo identity
  by design (it signs for all 17 accounts), so the mount cannot be narrowed per service.

## Scalability

The showcase runs the whole network on one PC; see spec section 7.8 for how the same images and the per-org peer
layout scale to separate hosts.

## Tests

`app/cdtest/deploy_test.go` runs `.cd/deploy.sh` against stubbed `docker`, `curl` and `deploy-cc.sh` (CI stage 2,
`go test ./...`). Test-only override: `PCBD_DEPLOY_ALLOW_REGISTRY=127.0.0.1:5000` accepts refs from a local registry.
