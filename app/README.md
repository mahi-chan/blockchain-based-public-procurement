# app: pcbd client and oracle simulators

Build output goes to `app/bin/` only (`go build -o bin/pcbd ./cmd/pcbd`, `go build -o bin/pcbd-oracle ./cmd/pcbd-oracle`).

## Oracle simulators (`pcbd-oracle bank|ibas`)

Both listen on a loopback address over mutual TLS. Trust rules an operator must keep:

- **`--pub` of `pcbd verify-attestation` must come from a trusted channel.** Take `bank-es256.pub.pem` / `ibas-es256.pub.pem` from the oracle operator's signed hand-over (or pin its fingerprint when the oracle is first set up), never from the state directory of the host being audited: an attacker who controls that host controls the key, the JWS and the log together. The check then only proves the attestation matches the ledger and the key you trust.
- **The `--client-ca` operator must not issue arbitrary CN/SAN values.** `--allow-client` pins a CN or SAN string; it is only as strong as the CA that signs client certificates. Use a CA dedicated to the oracle callers, issue certificates only to vetted callers, and never reuse a CA that lets others pick their own names.
- The oracles' ES256 keys, the per-run server key (memory only), attestations and dead letters live in `--state-dir` (0700; files 0600). The chaincode does not verify the JWS; the audit is `pcbd verify-attestation`.
- A payment event that fails 10 rounds in a row is parked in `<state-dir>/dead-letter/` and later events continue; the next start retries it once.

## pcbd client

`pcbd` is the command line client; `pcbd help` lists every command. Hardening notes (batch B2):

- **Opening committee 3-of-5.** `pcbd opening keygen --tender T` defaults to holders
  `lged/toc1,bppa/toc-bppa,cag/toc-cag,acc/toc-acc,bcc/toc-bcc` and threshold 3. No organisation may hold
  threshold-1 or more shares (the PE plus one ally must stay short), so the threshold is at least 3.
  `keygen`, `ParsePublicKey` and `Combine` all enforce it.
- **`opening reveal` with surplus partials.** With more than 3 partials it tries 3-subsets until the package
  decrypts and prints `warning: excluded wrong partial(s) from: <holders>` on stderr (at most 1000 subsets tried).
  With exactly 3 a wrong partial cannot be attributed.
- **`reveal`** reads `GetBid` first and refuses if the on-chain commitment differs from the saved secret (a reveal
  of the wrong secret would mark the bid INVALID for good).
- **Amounts never on argv.** `commit-bid`, `bid seal` take `--price-file F|-`, `commit-estimate` takes
  `--estimate-file F|-`. `F` must be a regular file with no group/world permissions; `-` reads stdin
  (`printf '%s\n' 950000 | pcbd --as bppa/bidder1 commit-bid --tender T --price-file -`).
- **Session.** `Submit` is a single attempt. Idempotent callers (reveal, opening reveal) use `SubmitIdempotent`:
  up to 3 attempts with jittered backoff on MVCC_READ_CONFLICT / PHANTOM_READ_CONFLICT, re-endorsing each time.
  Commit-timeout and commit-failure errors name the transaction ID. A timeout does not prove the transaction
  failed: check the ledger before resubmitting a non-idempotent call.
- **MSP folders** with more than one file in `keystore/` or `signcerts/` are refused (ambiguous after a rotation):
  remove the stale files.
- **demo.sh** refuses to run `network.sh down` when peer/chaincode containers or ledger volumes already exist,
  unless `PCBD_ALLOW_WIPE=1` (or `CI=true`).
