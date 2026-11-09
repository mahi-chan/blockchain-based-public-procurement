# app: pcbd client and oracle simulators

Build output goes to `app/bin/` only (`go build -o bin/pcbd ./cmd/pcbd`, `go build -o bin/pcbd-oracle ./cmd/pcbd-oracle`).

## Oracle simulators (`pcbd-oracle bank|ibas`)

Both listen on a loopback address over mutual TLS. Trust rules an operator must keep:

- **`--pub` of `pcbd verify-attestation` must come from a trusted channel.** Take `bank-es256.pub.pem` / `ibas-es256.pub.pem` from the oracle operator's signed hand-over (or pin its fingerprint when the oracle is first set up), never from the state directory of the host being audited: an attacker who controls that host controls the key, the JWS and the log together. The check then only proves the attestation matches the ledger and the key you trust.
- **The `--client-ca` operator must not issue arbitrary CN/SAN values.** `--allow-client` pins a CN or SAN string; it is only as strong as the CA that signs client certificates. Use a CA dedicated to the oracle callers, issue certificates only to vetted callers, and never reuse a CA that lets others pick their own names.
- The oracles' ES256 keys, the per-run server key (memory only), attestations and dead letters live in `--state-dir` (0700; files 0600). The chaincode does not verify the JWS; the audit is `pcbd verify-attestation`.
- A payment event that fails 10 rounds in a row is parked in `<state-dir>/dead-letter/` and later events continue; the next start retries it once.
