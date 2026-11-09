# pcbd client (app/)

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
