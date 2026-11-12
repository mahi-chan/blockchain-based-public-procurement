# ProcureChain-BD

Blockchain-based public procurement transparency for Bangladesh (Hyperledger Fabric 3.1.5, 7 SmartBFT orderers,
8 organisations). The report is in `report/`, the plan in `docs/IMPLEMENTATION_PLAN.md`.

## Client portal (showcase)

`app/cmd/pcbd-api` serves a government-style, server-rendered portal: each of 16 demo accounts signs in and walks a
whole tender through real Fabric transactions (publish, sealed bid, bank guarantee, threshold opening, reveal,
evaluation, award, complaint, performance security, milestones, payment). The public JSON dashboard stays at `/`.

```
scripts/showcase.sh start    # network + portal + tunnel; prints where the account sheet is (needs cloudflared installed by you)
scripts/showcase.sh link     # the current https://*.trycloudflare.com URL (changes on every tunnel start)
scripts/showcase.sh status | stop | reset-passwords
scripts/showcase.sh reset    # wipes the showcase ledger and accounts; asks you to type RESET (or --yes)
```

State and the account sheet live in `~/.procurechain-showcase` (never in the repo). Nothing is downloaded by the
scripts. Docs: [docs/DEMO_GUIDE.md](docs/DEMO_GUIDE.md) (walk-through for the teacher),
[docs/DEPLOYMENT.md](docs/DEPLOYMENT.md) (CI/CD, self-hosted runner, rollback).
