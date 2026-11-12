# ProcureChain-BD Client Portal and Continuous Deployment Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Turn `pcbd-api` into a government-style, server-rendered client portal where each of 17 demo accounts logs in and walks a whole tender through real Fabric transactions, and ship it with a CD pipeline (GHCR images by digest, self-hosted staging runner, per-component rollback) plus a one-command showcase kit reachable through a Cloudflare quick tunnel.

**Architecture:** One Go binary (`app/cmd/pcbd-api`) keeps the public JSON dashboard and adds `html/template` pages, server-side sessions, a task inbox computed from the event-built tender index plus reads as the logged-in identity, and custodial per-identity Fabric gateway sessions. All custodial state (account hashes, sessions, bid salts, opening shares, partials, deploy history) lives in one 0700 state directory outside the repo. CD extends the dotclaude template generically (`DEPLOY_RUNNER`, `IMAGES`) and a project `.cd/deploy.sh` upgrades chaincode/portal/oracle on the home PC with health checks and per-component rollback.

**Tech Stack:** Go 1.27.3, `html/template`, plain CSS, ~40 lines of plain JS (progressive enhancement), `golang.org/x/crypto/argon2` (new direct dependency), `golang.org/x/net/html` (already indirect; test-only a11y checks), Hyperledger Fabric 3.1.5 gateway, Kubo IPFS, Docker Compose, GitHub Actions (self-hosted runner for the deploy job only), cloudflared quick tunnel.

**Spec:** `docs/superpowers/specs/2026-11-10-client-portal-and-cd-design.md` (read it fully, including §10 "Calls made"; §10 overrides earlier sections where they differ).

## Global Constraints

- No Node toolchain anywhere. Plain JS only as progressive enhancement (countdowns, inbox refresh); every page works with JS off.
- CSP stays strict: `default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'` (the existing `secure()` header set). No inline `<script>`, `<style>`, `style=` or `on*=` attributes.
- CSRF token on every form; session cookie `HttpOnly`, `SameSite=Strict`, `Path=/`, `Secure` when the request came over HTTPS (TLS or `X-Forwarded-Proto: https` from a loopback peer).
- Sessions: idle timeout 30 min, absolute timeout 8 h; logout invalidates server-side.
- Passwords: random, 20 characters (spec: 16+), stored only as argon2id hashes (`m=65536 KiB, t=3, p=2`, 16-byte salt, PHC string) in a 0600 file; never logged, never in a URL.
- State dir default `~/.procurechain-showcase/state` (mode 0700, files 0600); override with `--state` flag or `PCBD_STATE_DIR` env. MSP material is read from `network/organizations` (read-only mount in containers).
- Reads for a logged-in user go through **that user's identity** (spec §10.5); a chaincode refusal on a read means "nothing to show", never an error page. Public pages read as `civil/public`.
- Site name text, exactly: `ProcureChain-BD — demonstration system`. Every page header shows organisation, role and account; every confirmation shows tx ID and signing identity. Pages that use custodial keys/salts say so: "Keys and salts for this step are held by the demonstration server (custodial gateway)."
- Accounts (spec §10.6), Fabric identity → login: `lged/pe1` PE officer, `lged/tec1` TEC chair, `lged/hope1` HOPE, `lged/eng1` engineer, TOC `lged/toc1`, `bppa/toc-bppa`, `cag/toc-cag`, `acc/toc-acc`, `bcc/toc-bcc`, bidders `bppa/bidder1`, `bppa/bidder2`, `bb/bank1` bank officer, `bppa/registrar1` registrar, `bppa/panel1` review panel, `civil/monitor1` civil monitor, `cag/auditor1` CAG auditor. `bppa/bidder3..5` have no login (simulated competitors only).
- Opening committee holders, exactly as `cmd/pcbd` `defaultHolders`: `lged/toc1,bppa/toc-bppa,cag/toc-cag,acc/toc-acc,bcc/toc-bcc`, threshold 3.
- `showcasetime` build: 1 rule day = 20 s, `SkewGrace` = 5 s, `RevealWindow` = 600 s; refuses to start unless `PCBD_ALLOW_SHOWCASETIME=1`.
- Images: `ghcr.io/<owner>/<repo>/<name>:<full commit sha>`, deployed only by `@sha256:` digest; never `latest`.
- Downloads of `cloudflared` and the GitHub Actions runner are manual steps that need the owner's explicit approval; no script downloads them.
- Never log secrets (passwords, session IDs, salts, shares, prices before opening, tokens).
- Existing CI (six stages), `scripts/demo.sh` and `app/e2e` must keep passing; `app` module total coverage ≥ 84% (`.ci/config COVERAGE_MIN=84`). Fast local test command: `.claude/test-cmd`.
- The chaincode changes only in its time-scale files and `checkBuild` (spec §5).
- Each group below ends mergeable and CI-green; one PR per group, branch names `impl/portal-1-foundation`, `impl/portal-2-journey`, `impl/portal-3-e2e`, `impl/portal-4-cd`, `impl/portal-5-showcase`.

## Review Focus

1. **Double submit / back-button resubmit** of a form (seal-and-submit, publish, reveal): the second POST must not create a second bid or overwrite a stored salt; it shows "You already submitted a bid for T" (test in Task 11).
2. **Hostile path and form input**: tender IDs, bidder IDs and complaint IDs from the URL reach state-file paths; `../`, `/`, NUL, 200-char IDs must give 400 before any file access; HTML in titles/grounds is escaped; amounts like `1,000`, `-5`, `1e9`, `99999999999999` are refused with a field error (tests in Tasks 3, 9, 10).
3. **Portal restart / CD redeploy mid-journey**: an existing session cookie, stored bid salts, shares and partials keep working with a new process on the same state dir (test in Task 4 and Task 11).
4. **Ledger or peer unavailable** (gateway down, IPFS down, bank oracle down): pages show a GOV.UK-style "service temporarily unavailable" summary with HTTP 503 and log the detail; no stack traces, no gRPC text, no 500 (test in Task 9).
5. **All tunnel traffic arrives from 127.0.0.1**: login rate-limiting per client must key on `Cf-Connecting-Ip` only when the TCP peer is loopback; one attacker cannot lock out the teacher's address by spraying one account and vice versa (test in Task 4).

---

## File Structure

Created in `app/cmd/pcbd-api/` (package `main`; one responsibility per file):

| File | Responsibility |
|---|---|
| `state.go` | state dir open/validate, paths, atomic 0600 JSON read/write, ID validation |
| `roster.go` | the 17 accounts + 3 simulated bidders, roles, titles, usernames |
| `accounts.go` | argon2id hashing, account store, lockout, `accounts` subcommand |
| `websession.go` | server-side sessions, cookies, CSRF, client address |
| `web.go` | template loading/rendering, page model, error summary, static files |
| `pool.go` | custodial per-identity Fabric sessions (`gateway` interface) |
| `portal.go` | `portal` struct, route registration, auth middleware, login/logout, `/healthz` |
| `timescale.go` | real/demo/showcase timing constants mirrored from the chaincode |
| `inbox.go` | `tasksFor` rule engine, inbox page, tender page, audit page |
| `actions.go` | action framework (GET form / POST run / PRG confirmation), error mapping, peer-sync wait |
| `act_pe.go` | publish, amend, close, finalise award; registrar: register opening key, debar |
| `act_bidder.go` | seal+submit, guarantee request, withdraw, reveal, complaint, simulated competitors |
| `act_bank.go` | bank oracle mTLS client; approve guarantee, performance security |
| `act_committee.go` | approve opening, provide opening share (+threshold reveal), evaluate, approve award, resolve complaint, milestones |
| `system.go` | System page, network health (orderer TCP, peer heights via qscc), deploy history |
| `web/templates/*.html`, `web/static/portal.css`, `web/static/portal.js` | layout and pages |

Also created: `app/internal/procure/` (shared tender-document/key-trust code moved out of `cmd/pcbd`), `chaincode/timescale_showcase.go`, `app/e2e/portal_*_test.go`, `app/portal.Dockerfile`, `app/oracle.Dockerfile`, `app/.dockerignore`, `deploy/showcase-compose.yaml`, `.cd/{config,deploy.sh,smoke.sh,remote.sh}`, `.github/workflows/{cd.yml,deploy.yml}`, `app/cdtest/deploy_test.go`, `scripts/showcase.sh`, `docs/DEMO_GUIDE.md`, `docs/DEPLOYMENT.md`.

**Must not change:** chaincode business rules (`contract.go`, `model.go`), `scripts/demo.sh`, existing e2e scenarios' behaviour, `.github/workflows/ci.yml` (template copy), `network/` scripts other than `deploy-cc.sh`, `network.sh` usage text and `compose/compose-cc.yaml`, `.claude/scope`, any `.env*`.

---

# Group 1 — Foundation (PR `impl/portal-1-foundation`)

### Task 1: `showcasetime` chaincode build, deploy mode and CI tag set

**Files:**
- Create: `chaincode/timescale_showcase.go`, `chaincode/timescale_showcase_test.go`
- Modify: `chaincode/timescale.go:1,14-15` (build line `//go:build !demotime && !showcasetime`, add `const showcaseBuild = false`), `chaincode/timescale_test.go:1` (same build line), `chaincode/timescale_demo.go` (add `const showcaseBuild = false`), `chaincode/main.go:72-79` (`checkBuild`), `chaincode/Dockerfile` (add `showcase` target), `network/scripts/deploy-cc.sh:3,13,36-39,135-138,162-164` (mode `showcase`), `network/compose/compose-cc.yaml` (6× `PCBD_ALLOW_SHOWCASETIME`), `network/network.sh` (usage text: `deploy [demo|showcase|real]`), `.ci/config:5` (`EXTRA_BUILD_TAGS=demotime showcasetime`)

**Interfaces:**
- Produces: build tag `showcasetime` (`//go:build showcasetime && !demotime`); constants `SecondsPerDay=20`, `SkewGrace=5`, `RevealWindow=600`, `demoBuild=false`, `showcaseBuild=true`; env opt-in `PCBD_ALLOW_SHOWCASETIME=1`; `deploy-cc.sh showcase` (label `procurechain_1.0_showcase_<imgid12>`); Docker target `showcase`.

- [ ] **Step 1: Write the failing test** `chaincode/timescale_showcase_test.go` (`//go:build showcasetime && !demotime`)

```go
func TestShowcaseDayIs20Seconds(t *testing.T) {
	if SecondsPerDay != 20 || SkewGrace != 5 || RevealWindow != 600 { t.Fatal(SecondsPerDay, SkewGrace, RevealWindow) }
	if MinTenderPeriod["RFQ"] != 7*20 { t.Fatal("RFQ period not scaled") } // 2 min 20 s
}
func TestShowcaseBuildRefusesToStartWithoutOptIn(t *testing.T) {
	err := checkBuild(func(string) string { return "" })
	if err == nil || !strings.Contains(err.Error(), "PCBD_ALLOW_SHOWCASETIME=1") { t.Fatalf("err = %v", err) }
	if checkBuild(env("PCBD_ALLOW_DEMOTIME", "1")) == nil { t.Fatal("the demotime opt-in must not unlock a showcase build") }
	if err := checkBuild(env("PCBD_ALLOW_SHOWCASETIME", "1")); err != nil { t.Fatal(err) }
}
```
(`env(k, v)` is a two-line helper in the same file returning a getenv func.)

- [ ] **Step 2: Run** `cd chaincode && go test -tags showcasetime ./...` — Expected: FAIL (redeclared `SecondsPerDay` from `timescale.go`, or undefined `showcaseBuild`).
- [ ] **Step 3: Implement** `timescale_showcase.go` with the constants above; add `showcaseBuild` to the other two timescale files; in `checkBuild` add a second branch: `showcaseBuild && getenv("PCBD_ALLOW_SHOWCASETIME") != "1"` → error text containing `showcasetime build (1 rule day = 20 s` and `set PCBD_ALLOW_SHOWCASETIME=1`.
- [ ] **Step 4: Run** `cd chaincode && go test ./... && go test -tags demotime ./... && go test -tags showcasetime ./... && go vet -tags showcasetime ./...` — Expected: all PASS.
- [ ] **Step 5: Dockerfile target.** Keep the production image the last (default) stage. Add `FROM build AS build-showcase` + `RUN ... go build ... -tags showcasetime -o /out/procurechain .` and a `FROM alpine...@sha256:... AS showcase` stage identical to the default runtime stage but copying from `build-showcase`. Verify: `docker build -q chaincode/ && docker build -q --target showcase chaincode/` both succeed; `docker run --rm $(docker build -q --target showcase chaincode/)` exits non-zero printing `PCBD_ALLOW_SHOWCASETIME=1`.
- [ ] **Step 6: deploy-cc.sh `showcase` mode.** `case "$MODE" in demo | showcase | real)`; showcase builds with `--target showcase`; `PCBD_ALLOW_SHOWCASETIME=1` exported only for showcase (`compose-cc.yaml` gets `PCBD_ALLOW_SHOWCASETIME: ${PCBD_ALLOW_SHOWCASETIME:-}` in each of the 6 services); the demo-over-real refusal at lines 135-138 becomes "a demo or showcase image must never replace a real one". Verify: `bash -n network/scripts/deploy-cc.sh` and, on a running dev network, `network/network.sh deploy showcase` then `network/network.sh smoke` print `smoke: all checks passed`.
- [ ] **Step 7:** `.ci/config` `EXTRA_BUILD_TAGS=demotime showcasetime` (space = two separate tag sets). Run `.claude/test-cmd` — PASS.
- [ ] **Step 8: Commit** `git add chaincode network .ci/config && git commit -m "chaincode: showcasetime build (1 day = 20 s) with opt-in guard; deploy-cc showcase mode"`

### Task 2: Transaction ID and block number from submits

**Files:**
- Modify: `app/internal/fabric/session.go:280-375`
- Test: `app/internal/fabric/session_grpc_test.go`

**Interfaces:**
- Produces: `type TxResult struct { Payload []byte; TxID string; Block uint64 }`; `func (s *Session) SubmitTx(fn string, args ...string) (TxResult, error)` (read-conflict retry, up to `maxAttempts`, like `SubmitIdempotent`). Existing `Submit*` signatures unchanged (they return `.Payload`).

- [ ] **Step 1: Write the failing tests**

```go
func TestSubmitTxReturnsTxIDAndBlock(t *testing.T) {
	s := connectFake(t, &fakeGateway{result: []byte("ok")})
	res, err := s.SubmitTx("Fn", "a")
	if err != nil || string(res.Payload) != "ok" || res.Block != 7 || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(res.TxID) { t.Fatal(res, err) }
}
func TestSubmitTxRetriesReadConflict(t *testing.T) { /* fakeGateway in conflict-once mode (as TestSubmitIdempotentRetriesReadConflict); want err == nil and 2 Submit calls */ }
```
(Use the existing `fakeGateway` field names; read lines 30-100 of the test file first.)
- [ ] **Step 2: Run** `cd app && go test ./internal/fabric/ -run SubmitTx` — FAIL (undefined `SubmitTx`).
- [ ] **Step 3: Implement**: `submitOnce` returns `(TxResult, error)` with `TxID: st.TransactionID` (or `commit.TransactionID()`), `Block: st.BlockNumber`; `submit` returns `TxResult`; wrappers take `.Payload`; add `SubmitTx`.
- [ ] **Step 4: Run** `cd app && go test ./internal/fabric/ ./cmd/... ` — PASS.
- [ ] **Step 5: Commit** `git commit -am "fabric: SubmitTx returns the transaction ID and block number"`

### Task 3: State directory, roster and argon2id account store with `accounts` subcommand

**Files:**
- Create: `app/cmd/pcbd-api/state.go`, `roster.go`, `accounts.go`, tests `state_test.go`, `accounts_test.go`
- Modify: `app/go.mod`, `app/go.sum` (`go get golang.org/x/crypto@latest`), `app/cmd/pcbd-api/main.go:28` (dispatch `accounts` subcommand before flag parsing)

**Interfaces:**
- Produces:
  - `type stateDir struct{ root string }`; `func openState(root string) (*stateDir, error)` (must exist, be a directory owned by the current uid, mode exactly 0700; else error naming the fix `chmod 700`); `func (s *stateDir) path(parts ...string) (string, error)` (each part passes `validID`); `func (s *stateDir) writeJSON(rel string, v any) error` (temp file + rename, 0600, parent dirs 0700); `func (s *stateDir) readJSON(rel string, v any) error` (`os.ErrNotExist` passes through); `func defaultStateDir(getenv func(string) string) string` (`$PCBD_STATE_DIR`, else `$HOME/.procurechain-showcase/state`).
  - `func validID(s string) bool` — `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$` and not containing `..`.
  - `type rosterEntry struct{ Identity, Org, Role, Title string; Login bool }`; `var roster []rosterEntry` (17 login + `bppa/bidder3..5` with `Login:false`); role constants equal to `network/users.csv` role names (`PE_OFFICIAL, TEC_CHAIR, HOPE, ENGINEER, TOC_MEMBER, BIDDER, ORACLE_BANK, REGISTRAR, REVIEW_PANEL, MONITOR`) plus `AUDITOR` for `cag/auditor1`; `func username(identity string) string` (`lged/pe1` → `lged-pe1`); `func rosterByUser(u string) (rosterEntry, bool)`; `func rosterByIdentity(id string) (rosterEntry, bool)`; `var tocHolders = []string{"lged/toc1","bppa/toc-bppa","cag/toc-cag","acc/toc-acc","bcc/toc-bcc"}`; `var simulatedBidders = []string{"bppa/bidder3","bppa/bidder4","bppa/bidder5"}`.
  - `func hashPassword(pw string) (string, error)`; `func verifyPassword(encoded, pw string) bool` (constant-time; false on malformed); `func newPassword() (string, error)` (20 chars, crypto/rand, alphabet without `0O1lI`).
  - `type account struct{ Username, Identity, Hash string; Failed int; LockedUntil int64 }` stored in `accounts.json` as `map[string]account`.
  - `type accountStore struct{...}`; `func newAccountStore(st *stateDir, now func() time.Time) *accountStore`; `func (s *accountStore) initAccounts(reset bool) ([]credential, error)` (`credential{Username, Identity, Title, Password string}`; refuses `accounts.json already exists` unless reset); `func (s *accountStore) authenticate(username, password, client string) (account, error)` returning `errBadLogin` or `*lockedError{Until time.Time}`.
  - Lockout: 5 consecutive failures for an account → locked 15 min; 20 failures from one client address within 15 min → that address locked 15 min (in memory). Unknown usernames run `verifyPassword` against a fixed dummy hash (equal timing) and count toward the client limit only.
  - CLI: `pcbd-api accounts init|reset-passwords [--state DIR] [--sheet FILE]` writes the account sheet (0600; default `<state>/../account-sheet.txt`; columns Organisation, Role, Username, Password, and the line "Hand this sheet over in person or by a private channel; it is never stored elsewhere.") and prints only `account sheet: <path>`. `reset-passwords` also deletes `sessions.json`.

- [ ] **Step 1: Write the failing tests**

```go
func TestOpenStateRequires0700(t *testing.T)           // 0755 dir → error contains "chmod 700"; missing dir → os.ErrNotExist
func TestStatePathRejectsTraversal(t *testing.T)       // for _, bad := range []string{"..", "../x", "a/b", "", "x\x00", strings.Repeat("a", 65)}: path("tenders", bad) errors
func TestWriteJSONIs0600AndAtomic(t *testing.T)        // mode 0600; no *.tmp left
func TestHashVerifyRoundTrip(t *testing.T)             // verify(hash("pw"),"pw") true; "pw2" false; strings.HasPrefix(h, "$argon2id$v=19$m=65536,t=3,p=2$")
func TestVerifyRejectsMalformed(t *testing.T)          // "", "$argon2id$", "$2a$..." → false, no panic
func TestNewPasswordLengthAndAlphabet(t *testing.T)    // len 20; no 0 O 1 l I; 100 draws all distinct
func TestInitAccountsCreates17AndRefusesTwice(t *testing.T) // len(creds)==17; second init error "already exists"; reset=true gives new passwords and old ones fail
func TestAccountLockoutAfter5Failures(t *testing.T)    // 5 bad → 6th with GOOD password returns *lockedError; after now+15m good password works and Failed resets
func TestClientLockoutAfter20Failures(t *testing.T)    // 20 bad from "203.0.113.9" over several usernames → good login from that client locked; same account from "198.51.100.1" works
func TestUnknownUserCountsOnlyAgainstClient(t *testing.T)
func TestAccountsCLIWritesSheetNotStdout(t *testing.T) // run([]string{"accounts","init","--state",dir}) ; stdout has no password; sheet mode 0600 contains "lged-pe1"
func TestRosterMatchesSpec(t *testing.T)               // exactly the 17 identities of spec §10.6 with Login true, 3 simulated with Login false
```
- [ ] **Step 2: Run** `cd app && go test ./cmd/pcbd-api/ -run 'State|Hash|Verify|Password|Accounts|Lockout|Roster'` — FAIL (undefined).
- [ ] **Step 3: Implement** the signatures above. argon2id via `argon2.IDKey(pw, salt, 3, 64*1024, 2, 32)`; PHC encoding with `base64.RawStdEncoding`.
- [ ] **Step 4: Run** the same command — PASS. Then `.claude/test-cmd` — PASS.
- [ ] **Step 5: Commit** `git commit -m "pcbd-api: state dir, roster, argon2id accounts with lockout and accounts subcommand"`

### Task 4: Sessions, login/logout, CSRF, client address

**Files:**
- Create: `app/cmd/pcbd-api/websession.go`, `portal.go`, tests `websession_test.go`, `portal_test.go`, `helpers_test.go`

**Interfaces:**
- Consumes: Task 3 `stateDir`, `accountStore`, `rosterByUser`.
- Produces:
  - `type webSession struct{ Username string; Created, LastSeen int64; CSRF string; Flash *confirmation }` persisted in `sessions.json` as `map[sha256hex(id)]webSession`.
  - `type sessionStore struct{...}`; `newSessionStore(st *stateDir, now func() time.Time) (*sessionStore, error)` (loads file); `create(username string) (id string, s *webSession, err error)` (32 random bytes, base64url); `get(id string) (*webSession, bool)` (idle 30 min / absolute 8 h, refreshes LastSeen, persists at most once a minute); `save(id string, s *webSession) error`; `destroy(id string)`; `destroyUser(username string)`.
  - Cookie `pcbd_session`; login double-submit cookie `pcbd_login` (random, 10 min).
  - `func clientAddr(r *http.Request) string` — `Cf-Connecting-Ip` only if `RemoteAddr` is loopback and the header parses as an IP; else the RemoteAddr host.
  - `func isHTTPS(r *http.Request) bool` — `r.TLS != nil` or (`X-Forwarded-Proto == "https"` and loopback peer).
  - `func sameOrigin(r *http.Request) bool` — `Origin` (or, if absent, `Referer`) host equals `r.Host`; both absent → false.
  - `type user struct{ entry rosterEntry; sessID string; sess *webSession }`; `type portal struct{ st *stateDir; accts *accountStore; sess *sessionStore; gw gateway; ipfs store; bank bankAPI; health healthProbe; api *api; ts timescale; now func() time.Time; tmpl *template.Template }` (fields for later tasks may be nil until then).
  - `func (p *portal) register(m *http.ServeMux)`; `func (p *portal) auth(h func(http.ResponseWriter, *http.Request, *user)) http.HandlerFunc` (no/expired session → 303 `/login?next=<path>` with `next` restricted to paths starting with `/` and not `//`); `func (p *portal) checkCSRF(r *http.Request, u *user) bool` (constant-time; also requires `sameOrigin`).
  - Routes: `GET /login`, `POST /login`, `POST /logout`.
  - Test helper (in `helpers_test.go`, used by every later task): `func newTestPortal(t *testing.T) (*portal, *fakeGW, map[string]string /*identity→password*/)`, `func (tp) login(t, identity) *http.Cookie`, `func postForm(t, h http.Handler, path string, c *http.Cookie, csrf string, v url.Values) *httptest.ResponseRecorder` (sets `Origin: http://example.com`, `Host: example.com`), `func csrfOf(t, body string) string`.

- [ ] **Step 1: Write the failing tests**

```go
func TestLoginSuccessSetsStrictHttpOnlyCookie(t *testing.T) // 303 to /inbox; cookie HttpOnly, SameSite=Strict, !Secure over http; Secure when X-Forwarded-Proto=https from 127.0.0.1
func TestLoginWrongPasswordShowsErrorSummary(t *testing.T)  // 401; body contains `id="error-summary"` and "Username or password is incorrect"; no password echoed
func TestLoginRequiresLoginCSRFAndOrigin(t *testing.T)      // missing pcbd_login cookie or Origin evil.example → 403
func TestLockedAccountMessageHasNoUsernameOracle(t *testing.T) // locked and unknown users both say "Too many attempts" only after the client threshold; unknown user never says "locked"
func TestSessionIdleAndAbsoluteTimeout(t *testing.T)        // now+31m → redirect to /login; touched every 20m, at 8h01m → redirect
func TestLogoutInvalidatesServerSide(t *testing.T)          // replaying the old cookie after POST /logout → 303 /login
func TestLogoutNeedsCSRF(t *testing.T)                      // POST /logout without csrf → 403, session still valid
func TestSessionSurvivesRestart(t *testing.T)               // new sessionStore on the same state dir accepts the old cookie (Review Focus 3)
func TestResetPasswordsDropsSessions(t *testing.T)
func TestNextParamIsLocalOnly(t *testing.T)                 // next=//evil.example, next=https://evil → redirect /inbox
func TestClientAddrTrustsCFHeaderOnlyFromLoopback(t *testing.T) // RemoteAddr 127.0.0.1:5 + Cf-Connecting-Ip 203.0.113.9 → "203.0.113.9"; RemoteAddr 192.0.2.1:5 + header → "192.0.2.1"; garbage header → peer (Review Focus 5)
```
- [ ] **Step 2: Run** `cd app && go test ./cmd/pcbd-api/ -run 'Login|Session|Logout|Next|ClientAddr|Reset'` — FAIL.
- [ ] **Step 3: Implement** the interfaces. Login form fields `username`, `password`, `csrf`; render through a minimal template until Task 5 (Task 5 replaces it). Never log usernames on failure paths except as `login failed for <client>`.
- [ ] **Step 4: Run** — PASS; `.claude/test-cmd` — PASS.
- [ ] **Step 5: Commit** `git commit -m "pcbd-api: server-side sessions, login/logout, lockout, CSRF"`

### Task 5: Government-style layout, templates, static assets, automated a11y check

**Files:**
- Create: `app/cmd/pcbd-api/web.go`, `web/templates/{layout,login,inbox,error,done}.html`, `web/static/portal.css`, `web/static/portal.js`, tests `web_test.go`, `a11y_test.go`
- Modify: `app/cmd/pcbd-api/index.go` (also embed `web`), `app/go.mod` (promote `golang.org/x/net` to a direct require for tests)

**Interfaces:**
- Produces:
  - `type page struct{ Title string; User *user; CSRF string; Errors []fieldError; Notice string; Data any; Now int64 }`; `type fieldError struct{ Field, Message string }`.
  - `func loadTemplates() (*template.Template, error)`; `func (p *portal) render(w http.ResponseWriter, r *http.Request, code int, name string, pg page)` (fills `User`, `CSRF`, `Now`).
  - Template funcs: `when(unix int64) string` (`2 Jan 2026 15:04:05` in `Asia/Dhaka`), `countdown(unix int64) template.HTML` → `<time datetime="RFC3339" data-countdown>` with server-computed "in 2 min 10 s" text.
  - Layout contract used by later tests: skip link `<a href="#main" class="skip">Skip to main content</a>`; `<header>` with `ProcureChain-BD — demonstration system`, and when logged in `<p id="who">{{Org}} · {{Title}} · {{Username}}</p>` plus a logout form; `<main id="main">`; error summary `<div id="error-summary" role="alert" tabindex="-1">` with `<a href="#f-<field>">` links; inputs carry `id="f-<field>"` and `aria-describedby="e-<field>"` when in error; footer custodial notice.
  - `GET /static/` serves `web/static` (cache `no-store` stays from `secure()`).
  - `portal.js` (≤ 60 lines): updates `[data-countdown]` every second; on `/inbox` reloads every 15 s unless a form field has focus. No inline handlers.
  - Test helper `func checkPage(t *testing.T, body string)` in `a11y_test.go` (parses with `golang.org/x/net/html`): `<html lang="en">`; exactly one `h1`; every non-hidden `input/select/textarea` has an `id` with a matching `label[for]`; no `style` attribute, no `<style>`, no `<script>` without `src`, no `on*` attribute; every `form[method=post]` has a hidden `csrf` input (except `/login`, which has its own); if `#error-summary` exists it has `role="alert"`; every `img` has `alt`; heading levels do not skip.

- [ ] **Step 1: Write the failing tests**

```go
func TestLoginPagePassesA11yCheck(t *testing.T)   // GET /login → checkPage
func TestLayoutShowsWhoIsSignedIn(t *testing.T)    // as lged/pe1: `id="who"` contains "LGED", "Procuring entity officer", "lged-pe1"
func TestErrorSummaryLinksToFields(t *testing.T)   // render with Errors{{"price","Enter a whole number"}} → `href="#f-price"`, field has aria-describedby="e-price"
func TestTitleIsEscaped(t *testing.T)              // Data title "<script>x</script>" → body contains "&lt;script&gt;" (Review Focus 2)
func TestStaticCSSServedWithCSP(t *testing.T)      // GET /static/portal.css 200, text/css, CSP header unchanged
func TestCheckPageCatchesInlineStyle(t *testing.T) // checkPage on `<p style="x">` fails (use a sub-testing.T recorder)
```
- [ ] **Step 2: Run** `cd app && go test ./cmd/pcbd-api/ -run 'A11y|Layout|ErrorSummary|Escaped|Static|CheckPage'` — FAIL.
- [ ] **Step 3: Implement.** Visual style: GOV.UK-like (system font stack, 19 px body, black on white, `#1d70b8` links, `#d4351c` error border, yellow `#ffdd00` focus ring, max width 960 px, contrast ≥ 4.5:1). Rewire Task 4's login page to `login.html`.
- [ ] **Step 4: Run** — PASS. **Step 5: Commit** `git commit -m "pcbd-api: accessible government-style layout, templates and a11y test helper"`

### Task 6: Custodial per-identity Fabric pool, timescale, wiring and `/healthz`

**Files:**
- Create: `app/cmd/pcbd-api/pool.go`, `timescale.go`, tests `pool_test.go`
- Modify: `app/cmd/pcbd-api/main.go` (flags, construct `portal`, replace `newTxRunner` with the pool), `handlers.go:42-57` (`routes` calls `p.register` when portal enabled; add `GET /healthz`), `helpers_test.go` (`fakeGW`)

**Interfaces:**
- Produces:
  - `type gateway interface { Evaluate(identity, fn string, args ...string) ([]byte, error); Submit(identity, fn string, args ...string) (fabric.TxResult, error); Attribute(identity, name string) (string, error); Admin(org string) (evaluator, error) }` where `type evaluator interface{ Evaluate(fn string, args ...string) ([]byte, error) }` (Admin returns an `<org>/Admin` session on chaincode `qscc`, for heights only).
  - `type pool struct{...}`; `func newPool(base fabric.Config) *pool`; refuses identities not in `roster` (incl. simulated) and not `<peer-org>/Admin`, error `identity not served by this portal`; caches one `*fabric.Session` per identity+chaincode (cap 40); `Submit` uses `SubmitTx`; `Close()`.
  - `type store interface{ Add([]byte) (string, error); Cat(string) ([]byte, error) }` (satisfied by `ipfs.Kubo`).
  - `type timescale struct{ Day, Grace, RevealWindow int64 }`; `var timescales = map[string]timescale{"real": {86400, 900, 259200}, "demo": {5, 2, 180}, "showcase": {20, 5, 600}}` (comment: mirrors chaincode `timescale*.go`; change both together).
  - New flags: `--state` (default `defaultStateDir(os.Getenv)`), `--timescale real|demo|showcase` (default `real`), `--ipfs-api` (default `$PCBD_IPFS_API` or `ipfs.DefaultAPI`), `--bank-url` (default `https://127.0.0.1:8091`), `--bank-ca` (default `<state>/oracle/bank-tls.crt`), `--oracle-client-cert`/`--oracle-client-key` (default `<state>/oracle-client/portal.crt|.key`). If `openState` fails with `os.ErrNotExist`, log `portal disabled: no state dir at <path> (run scripts/showcase.sh start)` and serve public pages only; other errors abort. `--demo-actors` keeps working (now via the pool).
  - `GET /healthz`: evaluates `GetTender` `__healthz__` as `civil/public`; a chaincode "not found" error or success → 200 `{"status":"ok","ledger":"ok"}`; gateway error → 503 `{"status":"degraded","ledger":"unavailable"}`. `.cd/deploy.sh` relies on these exact bodies.
  - `fakeGW` (test): `data map[string]string` keyed `"identity|Fn|arg1|arg2"`, `errs map[string]error`, `subs []call{Identity, Fn string; Args []string}`, `attrs map[string]string` (`"bppa/bidder1|bidderId"` → `B001`), returns `TxResult{TxID: fmt.Sprintf("%064x", n), Block: uint64(n)}`.

- [ ] **Step 1: Write the failing tests**

```go
func TestPoolRefusesIdentityOutsideRoster(t *testing.T) // newPool(cfg).Submit("lged/Admin", ...) and ("bppa/evil", ...) → error "identity not served by this portal"
func TestHealthzOKWhenChaincodeAnswersNotFound(t *testing.T) // fake Evaluate returns status.Error(codes.Unknown,"tender __healthz__ not found") → 200 body {"status":"ok","ledger":"ok"}
func TestHealthzDegradedWhenGatewayDown(t *testing.T)   // codes.Unavailable → 503 `"ledger":"unavailable"`
func TestPortalDisabledWithoutStateDir(t *testing.T)    // run with --state /nonexistent: GET /login 404, GET /api/tenders 200 (existing behaviour)
func TestTimescalesMirrorChaincode(t *testing.T)        // showcase {20,5,600}; demo {5,2,180}; real {86400,900,259200}
func TestDemoTxStillWorksThroughPool(t *testing.T)      // existing demoTx tests keep passing (adjust their fake to the gateway interface)
```
- [ ] **Step 2: Run** `cd app && go test ./cmd/pcbd-api/` — FAIL.
- [ ] **Step 3: Implement.** `Attribute` uses `Session.Identity().Attribute(name)`.
- [ ] **Step 4: Run** `.claude/test-cmd` — PASS; `cd app && go test -cover ./cmd/pcbd-api/` ≥ 85%.
- [ ] **Step 5: Live check** (dev network up): `go run ./cmd/pcbd-api --network ../network --state $(mktemp -d -p /tmp)` after `chmod 700` and `accounts init`; sign in as `lged-pe1`; `curl -s 127.0.0.1:8090/healthz` → ok.
- [ ] **Step 6: Commit; open PR 1** `git commit -m "pcbd-api: custodial identity pool, timescale flag, /healthz"`; push `impl/portal-1-foundation`, `gh pr create --fill`.

---

# Group 2 — Journey screens (PR `impl/portal-2-journey`)

### Task 7: Move tender-document trust code to `internal/procure`

**Files:**
- Create: `app/internal/procure/procure.go`, `procure_test.go`
- Modify: `app/cmd/pcbd/sealedcmds.go:170-295,404-465` (call the package; delete the moved code), `app/cmd/pcbd/main.go:23`

**Interfaces:**
- Produces (moved verbatim, exported, behaviour and error texts unchanged):
  - `type Evaluator interface{ Evaluate(fn string, args ...string) ([]byte, error) }`; `type Store interface{ Add([]byte) (string, error); Cat(string) ([]byte, error) }`
  - `type TenderDocument struct{ Title, Method string; OpeningKey opening.PublicKey; Attachments []string }` (same JSON tags)
  - `func TrustedKey(l Evaluator, s Store, tender, docCID string, local *opening.PublicKey) (opening.PublicKey, error)` (the `pubFile` check becomes the optional `local` key)
  - `func OpenedStatus(s string) bool`; `func RequireOpened(l Evaluator, tender string) error`
  - `type ChainBid struct{ Commitment, PackageCID, Status string }`; `func FetchPackage(l Evaluator, s Store, tender, bidder string) (ChainBid, sealed.Package, error)`
  - `const EstimateKey = "ESTIMATE"`; `const DefaultHolders = "lged/toc1,bppa/toc-bppa,cag/toc-cag,acc/toc-acc,bcc/toc-bcc"`

- [ ] **Step 1: Write failing tests** in `procure_test.go` porting the key-trust cases from `cmd/pcbd/sealedcmds_test.go` (`TestBidSealRefusesDocumentThatDoesNotMatchChainHash`, `...KeyThatIsNotTheRegisteredOne`, `TestOpeningRevealRefusesUnregisteredKey`, `...PassesOtherOpeningKeyErrorsThrough`, `TestOpeningPartialRefusedBeforeOpened`, `TestOpeningPartialPackageProblems`) as direct calls with a map-backed `Evaluator` and `Store`; assert the same error substrings (`does not hash to the docHash`, `is not the key registered on chain by BPPA`, `no registered opening key`, `opening needs OPENED`, `has no package CID on chain`).
- [ ] **Step 2: Run** `cd app && go test ./internal/procure/` — FAIL.
- [ ] **Step 3: Move the code**; `cmd/pcbd` wraps `readPublicKey(pubFile)` into `local`.
- [ ] **Step 4: Run** `cd app && go test ./internal/procure/ ./cmd/pcbd/ -cover` — PASS, `internal/procure` ≥ 85%, all existing `cmd/pcbd` tests unchanged and green.
- [ ] **Step 5: Commit** `git commit -m "procure: share tender-document and key-trust checks between CLI and portal"`

### Task 8: Audit index, inbox rule engine, tender and audit pages

**Files:**
- Create: `app/cmd/pcbd-api/inbox.go`, `web/templates/{inbox,tender,audit}.html`, test `inbox_test.go`
- Modify: `app/cmd/pcbd-api/handlers.go:35-40,343-357` (`entry.audit`, `track` signature), `main.go:93-112` (`follow` passes tx ID and block), `handlers_test.go` (update `track` calls)

**Interfaces:**
- Consumes: Tasks 4-6.
- Produces:
  - `type auditEvent struct{ Name, TxID string; Block uint64 }`; `entry.audit []auditEvent` (dedupe on `TxID+Name`, cap 500); `func (a *api) track(name string, payload []byte, txID string, block uint64)`; `func (a *api) audit(id string) []auditEvent`; `func (a *api) tenderIDs() []string`.
  - `type tenderState struct{ TenderID, Title, Method, Status, PEMSP, WinnerBidderID, PerformanceSecurityRef string; ClosingAt, OpeningAt, StandstillEndsAt, AwardedAt, WinningPrice, BidSecurityAmount int64; OpenComplaints int; OpeningMSPs []string; Milestones []int64 }` (JSON tags as `GetTender`).
  - `type task struct{ TenderID, Title, Action, Href string; DueAt, AvailableAt int64; Optional bool }`
  - `type facts struct{ MyBid *bidView; KeyRegistered, SharesDealt, MyPartialsStored bool; CommittedBids int; GuaranteeRequests []guaranteeRequest; Complaints []complaintView; Milestones map[int]milestoneView }` — gathered by `func (p *portal) factsFor(u *user, t tenderState) facts` with reads **as `u`** (refusals → zero values).
  - `func tasksFor(e rosterEntry, msp string, t tenderState, f facts, now int64, ts timescale) []task` — pure; the rules table below is the spec of this function.
  - Routes: `GET /inbox` (auth), `GET /tenders/{id}` (auth; `GetTender`, `ListBids`, `ListFlags`, `ListComplaints` read as the user — whatever the chaincode returns; bidder additionally sees its own stored price from its secret store), `GET /tenders/{id}/audit` (public: event name, tx ID, block).

Inbox rules (`now` = server time; "avail" = `AvailableAt`, the page shows "available at …" and the button is still a real submit):

| Role | Condition | Action text | Href | Due / avail |
|---|---|---|---|---|
| PE_OFFICIAL | always | Publish a new tender | `/act/publish` | – |
| PE_OFFICIAL | PUBLISHED, now < closingAt | Amend tender (optional) | `/act/amend/{id}` | due closingAt |
| PE_OFFICIAL | PUBLISHED, now ≥ closingAt − 30 | Close bidding | `/act/close/{id}` | avail closingAt+grace |
| PE_OFFICIAL | AWARD_PROPOSED, openComplaints = 0 | Finalise award | `/act/finalize-award/{id}` | avail standstillEndsAt+grace |
| REGISTRAR | PUBLISHED, SharesDealt, !KeyRegistered | Anchor the opening key | `/act/register-key/{id}` | due closingAt |
| REGISTRAR | always | Debar a bidder | `/act/debar` | – |
| BIDDER | PUBLISHED, KeyRegistered, now < closingAt, MyBid = nil | Submit a sealed bid | `/act/bid/{id}` | due closingAt |
| BIDDER | PUBLISHED, MyBid COMMITTED, !securityVerified, no own request | Ask your bank for the bid guarantee | `/act/guarantee-request/{id}` | due closingAt |
| BIDDER | PUBLISHED, MyBid COMMITTED, now < closingAt | Withdraw your bid (optional) | `/act/withdraw/{id}` | due closingAt |
| BIDDER | OPENED, MyBid COMMITTED, now < openingAt+revealWindow | Reveal your bid | `/act/reveal/{id}` | due openingAt+revealWindow |
| BIDDER | AWARD_PROPOSED/UNDER_REVIEW, MyBid ≠ nil, winner ≠ me, now < standstillEndsAt | File a complaint (optional) | `/act/complaint/{id}` | due standstillEndsAt |
| ORACLE_BANK | each pending guarantee request | Approve bid guarantee for {bidder} | `/act/guarantee-approve/{id}/{bidder}` | due closingAt |
| ORACLE_BANK | AWARDED, performanceSecurityRef = "" | Issue the performance security | `/act/performance/{id}` | due awardedAt+28·day |
| TOC_MEMBER | CLOSED, own MSP ∉ openingMSPs | Approve opening | `/act/approve-opening/{id}` | avail openingAt+grace |
| TOC_MEMBER | OPENED, CommittedBids > 0, holder, !MyPartialsStored | Provide your opening share | `/act/share/{id}` | due openingAt+revealWindow |
| TEC_CHAIR | OPENED | Finalise the evaluation | `/act/evaluate/{id}` | avail now if CommittedBids = 0 else openingAt+revealWindow+grace |
| HOPE | EVALUATED | Approve the award | `/act/approve-award/{id}` | – |
| REVIEW_PANEL | each OPEN complaint | Decide complaint {cid} | `/act/resolve/{id}/{cid}` | due filedAt+14·day |
| ENGINEER / MONITOR | CONTRACTED, milestone n not PAID, own role ∉ approvalRoles | Approve milestone {n} | `/act/milestone/{id}/{n}` | – |
| AUDITOR | status not in {CONTRACTED, FAILED} | Review tender (oversight view) | `/tenders/{id}` | – |

- [ ] **Step 1: Write the failing tests** — one table test `TestTasksFor` with ≥ 1 positive and 1 negative row per line of the table above (e.g. bidder with existing bid gets no "Submit a sealed bid"; TOC whose MSP already approved gets no "Approve opening"; close before closingAt−30 absent); plus:

```go
func TestInboxPageListsTasksWithCountdowns(t *testing.T) // as lged/pe1 with one PUBLISHED tender → "Amend tender", `data-countdown`; checkPage
func TestInboxReadsAsLoggedInUser(t *testing.T)          // fakeGW.got contains "bppa/bidder1|GetTender|T1", never "civil/public|ListBids|T1" for a bidder's inbox
func TestReadRefusalMeansNothingToShow(t *testing.T)    // GetBid as bidder errors "confidential" → 200 inbox without that task, no error summary
func TestTenderPageShowsOnlyWhatChaincodeReturns(t *testing.T) // bidder1 page before OPENED: fake ListBids as bidder1 returns redacted → body lacks "B002"
func TestAuditPagePublicListsTxIDs(t *testing.T)         // after track(..., "ab"*32, 9) GET /tenders/T1/audit without login → 200, tx id present
func TestTrackDedupesReplayedEvents(t *testing.T)
func TestTenderIDInURLValidated(t *testing.T)            // GET /tenders/..%2Fx → 400 (Review Focus 2)
```
- [ ] **Step 2: Run** `cd app && go test ./cmd/pcbd-api/ -run 'Tasks|Inbox|Read|TenderPage|Audit|Track|TenderID'` — FAIL.
- [ ] **Step 3: Implement.** Inbox loops `api.tenderIDs()` (newest 50) and reads each as the user; group tasks under "Waiting for you" / "Optional" / "Coming up" (AvailableAt in the future).
- [ ] **Step 4: Run** — PASS. **Step 5: Commit** `git commit -m "pcbd-api: task inbox per role, tender and audit pages read as the signed-in identity"`

### Task 9: Action framework, confirmations, chaincode error summaries, peer sync

**Files:**
- Create: `app/cmd/pcbd-api/actions.go`, `web/templates/{action,done}.html`, test `actions_test.go`
- Modify: `app/cmd/pcbd-api/handlers.go:79-94` (`fail` uses `classify`)

**Interfaces:**
- Produces:
  - `type field struct{ Name, Label, Hint, Kind string /* text|number|textarea|select|hidden */; Options []string; Required bool; Max int }`
  - `type form map[string]string`
  - `type action struct{ Name, Title, Intro string; Roles []string; Custodial bool; Fields func(p *portal, u *user, id, sub string) ([]field, form /*defaults*/); Run func(p *portal, u *user, id, sub string, in form) (confirmation, []fieldError, error) }`
  - `type confirmation struct{ Action, TenderID, Signer string; Txs []txRef; Notes []string; At int64 }`; `type txRef struct{ Label, TxID string; Block uint64 }`
  - `var actions = map[string]*action{}` filled by `func registerAction(a *action)` from `init()` in the `act_*.go` files.
  - Routes `GET /act/{name}`, `GET /act/{name}/{id}`, `GET /act/{name}/{id}/{sub}` and the same three with `POST`. `id`/`sub` must pass `validID` (else 400). Role not in `Roles` → 403 page "This action belongs to …" (UI guard only; the chaincode remains the authority). POST: CSRF → parse (`MaxBytesReader 64 KiB`) → `Run` → field errors: 400 + error summary; chaincode refusal: 422 + error summary with the chaincode message; unavailable: 503 + "The ledger is temporarily unavailable. Nothing was recorded. Try again in a minute." (detail logged); success: `sess.Flash = &c`, `p.awaitPeers(maxBlock)`, 303 `/done`.
  - `GET /done` (auth): shows and clears the flash; `<dd id="txid">` for the first tx and `<td class="txid">` for every tx, `<dd id="signer">`; link to `/tenders/{id}/audit`.
  - `func classify(err error) (msg string, kind errKind)` with kinds `errChaincode` (gRPC Aborted/Unknown/InvalidArgument/FailedPrecondition/NotFound, `*fabric.CommitFailure`) → `fabric.ErrorMessage(err)`; `errUnavailable` otherwise.
  - `type healthProbe interface{ orderersUp() (up, total int); peerHeights() []peerHeight }`; `type peerHeight struct{ Org string; Height uint64; OK bool }` (declared here; the real probe comes in Task 13, tests use a fake).
  - `func (p *portal) awaitPeers(block uint64)` — polls `health.peerHeights()` every 300 ms until every peer height > block or 15 s; never fails the action.
  - Helpers: `func parseAmount(s string) (int64, bool)` (digits only, 1 ≤ v ≤ 10^12); `func hashText(s string) string` (hex SHA-256).

- [ ] **Step 1: Write the failing tests** (using a test-only action registered in the test)

```go
func TestActionPostWithoutCSRFIs403(t *testing.T)
func TestActionFieldErrorsRenderSummary(t *testing.T)       // 400, `href="#f-price"`, checkPage
func TestChaincodeRefusalShownVerbatim(t *testing.T)        // Run returns status.Error(codes.Unknown,"bids of tender T1 are confidential until it is opened") → 422, body contains that sentence
func TestGatewayDownIs503WithoutDetail(t *testing.T)        // codes.Unavailable "dial tcp 127.0.0.1:7051" → 503; body lacks "7051" (Review Focus 4)
func TestSuccessRedirectsToDoneWithTxID(t *testing.T)       // 303 /done; GET /done shows `id="txid"` 64 hex and `id="signer"` "lged/pe1"; second GET /done → no confirmation
func TestWrongRoleIs403(t *testing.T)
func TestBadIDInPathIs400BeforeRun(t *testing.T)            // /act/test/..%2F..%2Fx → 400; Run not called (Review Focus 2)
func TestParseAmount(t *testing.T)                          // "1000"→ok; "1,000","-5","1e9","0","9999999999999", " 1" → !ok
func TestAwaitPeersGivesUpAfter15s(t *testing.T)            // fake clock/heights never reach → returns
```
- [ ] **Step 2: Run** — FAIL. **Step 3: Implement.** **Step 4: Run** — PASS.
- [ ] **Step 5: Commit** `git commit -m "pcbd-api: action framework with confirmations, chaincode error summaries and peer sync"`

### Task 10: Procuring entity and registrar actions

**Files:**
- Create: `app/cmd/pcbd-api/act_pe.go`, test `act_pe_test.go`

**Interfaces:**
- Consumes: Task 7 `procure.TenderDocument`, `procure.EstimateKey`; Task 9 framework; `opening.Generate`, `opening.KeyHash`, `opening.CanonicalBytes`, `sealed.SaveSecret`, `sealed.EstimateCommitment`, `sealed.NewSalt`.
- Produces state files: `tenders/<id>.json` = `type tenderMeta struct{ DocCID, KeyHash, Title, Method string; Amendments int }`; `shares/<id>/public.json` and `shares/<id>/<org>-<user>.share.json` (dealer output, as `cmd/pcbd` keygen writes them); estimate secret in `secrets/lged/` (one store for the LGED organisation, read by the TEC chair).
- Actions (name → Fabric call as the signed-in identity):
  - `publish` (PE_OFFICIAL): fields `title` (≤120), `method` (RFQ|LTM|OTM, default RFQ), `estimate`, `bidSecurity` (default 10000), `minBidders` (default 3), `periodDays` (default min period of method + 3 rule days). Generates tender ID `T-<yyyymmdd>-<4 upper-hex random>`. Steps: dealer split as the neutral BPPA registrar (custodial; `opening.Generate(id, tocHolders, 3)`), tender document to IPFS, estimate commitment, `PublishTender(id, title, method, docHash, estimateCommitment, bidSecurity, minBidders, closingAt, openingAt)` with `closingAt = now + periodDays·day + 30`, `openingAt = closingAt + day`. Note on confirmation: "Next: the BPPA registrar anchors the opening key."
  - `amend` (PE_OFFICIAL): fields `extendDays` (≥0), `reason` (textarea, ≤2000). New document = same key, `Attachments: ["amendment-<n>: sha256 <reasonHash>"]` → IPFS; `AmendTender(id, newDocHash, newClosingAt, reasonHash)`; update `tenderMeta.DocCID` only after the tx succeeds.
  - `close` (PE_OFFICIAL): `CloseTender(id)`. `finalize-award` (PE_OFFICIAL): `FinalizeAward(id)`.
  - `register-key` (REGISTRAR): `RegisterOpeningKey(id, KeyHash(shares/<id>/public.json))`.
  - `debar` (REGISTRAR): fields `bidderID` (select B001..B005), `untilDays` (1..365), `orderRef` (≤64) → `DebarBidder(bidderID, now+untilDays·day, orderRef)`.

- [ ] **Step 1: Write the failing tests**

```go
func TestPublishDealsSharesAndPublishes(t *testing.T) // fakeGW.subs[0] == {"lged/pe1","PublishTender",[id,"Road",...]}; closingAt-now == 10*20+30 for showcase RFQ default; 5 share files 0600 + public.json; tenderMeta.DocCID == fake IPFS CID; sha256(doc bytes in fake IPFS) == args[3]
func TestPublishValidatesInput(t *testing.T)          // title "", estimate "1,000", periodDays "x" → 400 with three summary links; no IPFS add, no submit
func TestPublishRefusedByChaincodeLeavesNoMeta(t *testing.T) // fake PublishTender error "LGEDMSP is not a registered procuring entity" → 422 with that text; tenders/<id>.json absent
func TestRegisterKeyUsesDealtHash(t *testing.T)       // args == [id, opening.KeyHash(pub)] as bppa/registrar1
func TestAmendKeepsKeyAndUpdatesCID(t *testing.T)     // new doc's OpeningKey equals the original; meta.DocCID changes only after success
func TestDebarComputesUntil(t *testing.T)
func TestCloseBeforeTimeShowsChaincodeReason(t *testing.T) // fake "closingAt not reached yet (plus the 5 s clock-skew grace)" → 422 shows it
```
- [ ] **Step 2: Run** `cd app && go test ./cmd/pcbd-api/ -run 'Publish|RegisterKey|Amend|Debar|Close'` — FAIL. **Step 3: Implement.** **Step 4: Run** — PASS.
- [ ] **Step 5: Commit** `git commit -m "pcbd-api: publish (dealer split, tender document, estimate commitment), amend, close, finalise award, register key, debar"`

### Task 11: Bidder, bank and simulated competitor actions

**Files:**
- Create: `app/cmd/pcbd-api/act_bidder.go`, `act_bank.go`, tests `act_bidder_test.go`, `act_bank_test.go`

**Interfaces:**
- Consumes: Task 7 `procure.TrustedKey`; `sealed.Encrypt/SaveSecret/LoadSecret/SecretExists/BidCommitment`.
- Produces:
  - `func (p *portal) sealAndSubmit(identity, tenderID string, price int64) (sealed.Secret, fabric.TxResult, error)` — bidderID from `gw.Attribute(identity,"bidderId")`; refuses `errAlreadyBid` if `sealed.SecretExists(secrets/<org>-<user>, tender, bidder)`; `TrustedKey` read as the bidder; encrypt, IPFS add, `SaveSecret`, `SubmitBid(tender, commitment, packageCID)` (same as `pcbd bid submit`).
  - `type guaranteeRequest struct{ TenderID, BidderID string; Amount, ValidUntil, RequestedAt int64 }` in `requests/<tender>/<bidder>.json`; `ValidUntil = closingAt + 121·day`, `Amount = bidSecurityAmount`.
  - `type bankAPI interface{ Guarantee(tender, bidder string, amount, validUntil int64) (bankReceipt, error); Performance(tender string, amount int64) (bankReceipt, error) }`; `type bankReceipt struct{ Ref, TxStatus, ChainRef string }`; `type bankClient struct{ url, caFile, certFile, keyFile string }` — mTLS, re-reads `caFile` on every call (the oracle writes a new certificate per run), 150 s timeout, non-2xx → error carrying the oracle's `{"error":…}` text; connection failure → `errUnavailable`.
  - Actions: `bid` (BIDDER; field `price`; `Custodial`; double POST → 409 page "You already submitted a bid for T…" without a second submit), `guarantee-request` (BIDDER; no tx; confirmation note "Request sent to your bank; the bank officer approves it."), `withdraw` (BIDDER; `WithdrawBid(id)`), `reveal` (BIDDER; `LoadSecret` → `RevealBid(id, bidder, price, salt)`; confirmation shows the result `REVEALED`/`INVALID`), `complaint` (BIDDER; `grounds` textarea ≤2000 → `FileComplaint(id, "C-<bidder>-<unix>", hashText(grounds))`; grounds saved to `complaints/<id>/<cid>.txt` for the panel), `guarantee-approve` (ORACLE_BANK; `{id}/{bidder}`; `bank.Guarantee`, then delete the request file; confirmation lists oracle ref and chain ref, and "recorded on chain by bb/bank1 through the bank oracle; see the audit trail for the transaction ID"), `performance` (ORACLE_BANK; `amount` default 10% of winningPrice; `bank.Performance`), `simulate` (any logged-in role; refused with field error "Bidding closed at …" when now ≥ closingAt; for each of `simulatedBidders` without a stored secret: `sealAndSubmit` with price = estimate × {0.95, 1.04, 1.09} (estimate from `secrets/lged`), then `bank.Guarantee`; confirmation lists every tx; idempotent).

- [ ] **Step 1: Write the failing tests**

```go
func TestSealAndSubmitStoresSaltAndSubmitsCommitment(t *testing.T) // subs[0] {"bppa/bidder1","SubmitBid",[T1, commit, cid]}; LoadSecret(...).Commitment == commit; price never in fakeGW args
func TestBidDoubleSubmitRefused(t *testing.T)            // second POST → 409, len(subs)==1, salt file unchanged (Review Focus 1)
func TestBidRefusesUnregisteredKey(t *testing.T)         // TrustedKey error text shown, no IPFS add of a package
func TestRevealUsesStoredSaltAfterRestart(t *testing.T)  // new portal on same state dir → RevealBid args [T1,"B001","900000",salt] (Review Focus 3)
func TestComplaintHashesGrounds(t *testing.T)            // args[2] == hashText("late"); grounds file 0600
func TestGuaranteeFlowRequestThenApprove(t *testing.T)   // request file appears; bank inbox has task; approve calls fakeBank.Guarantee(T1,B001,10000,closing+121*20); file removed
func TestBankDownIs503(t *testing.T)
func TestSimulateSubmitsThreeAndGuarantees(t *testing.T) // 3 SubmitBid as bidder3..5, 3 bank.Guarantee; second run → 0 new
func TestSimulateRefusedAfterClosing(t *testing.T)       // now = closingAt → 400 "Bidding closed at"
func TestBankClientMTLS(t *testing.T)                    // httptest.NewUnstartedServer with RequireAndVerifyClientCert; client cert accepted; 409 body {"error":"already issued"} → error contains "already issued"
```
- [ ] **Step 2: Run** `cd app && go test ./cmd/pcbd-api/ -run 'Seal|Bid|Reveal|Complaint|Guarantee|Bank|Simulate'` — FAIL. **Step 3: Implement.** **Step 4: Run** — PASS.
- [ ] **Step 5: Commit** `git commit -m "pcbd-api: bidder journey, bank approvals through the bank oracle, simulated competitors"`

### Task 12: Committee, award, review panel and milestone actions

**Files:**
- Create: `app/cmd/pcbd-api/act_committee.go`, test `act_committee_test.go`

**Interfaces:**
- Consumes: `procure.RequireOpened`, `procure.FetchPackage`, `procure.TrustedKey`, `opening.ParseShare/PartialDecrypt/CombineVerified`, `sealed.DecryptWithS`.
- Produces:
  - Partials in `partials/<tender>/<bidder>/<org>-<user>.json` (0600).
  - Actions: `approve-opening` (TOC_MEMBER; `ApproveOpening(id)`), `share` (TOC_MEMBER; `Custodial`; requires `RequireOpened` as the member; for every bid with status COMMITTED in `ListBids` read as the member: `FetchPackage`, `PartialDecrypt(share, K)`, store; then for every bid with ≥ 3 stored partials: `CombineVerified` (open check = `DecryptWithS` succeeds), commitment check, `RevealBid(id, bidder, price, salt)` **as the member who completed the threshold**; confirmation lists one `txRef` per revealed bid and a note per bid still short of 3 partials), `evaluate` (TEC_CHAIR; fields `milestones` default = lowest REVEALED price with `securityVerified` among bids read as the TEC chair, `nonResponsive` optional comma list; `FinalizeEvaluation(id, estimate, salt, nonRespJSON, scheduleJSON)` using the `secrets/lged` estimate secret, checked with `EstimateCommitment` first), `approve-award` (HOPE; `ApproveAward`), `resolve` (REVIEW_PANEL; `{id}/{cid}`; shows stored grounds text; fields `decision` UPHELD|DISMISSED, `reasons` → `ResolveComplaint(id, cid, decision, hashText(reasons))`), `milestone` (ENGINEER, MONITOR; `{id}/{n}`; field `evidence` text → `ApproveMilestone(id, n, hashText(evidence))`; note "IBAS pays automatically once both approvals are recorded").

- [ ] **Step 1: Write the failing tests** (real `opening.Generate` keys and `sealed.Encrypt` packages in the fake IPFS so the crypto runs for real)

```go
func TestShareBeforeOpenedRefused(t *testing.T)          // "tender T1 is CLOSED, opening needs OPENED"; no partial files
func TestThirdShareRevealsAllSealedBids(t *testing.T)    // toc1, toc-acc share → no RevealBid; toc-bcc → RevealBid for B002..B005 as "bcc/toc-bcc" with the sealed prices
func TestShareSkipsAlreadyRevealedBids(t *testing.T)
func TestShareRefusesCommitmentMismatch(t *testing.T)    // tampered chain commitment → no RevealBid, error names the bidder
func TestEvaluateDefaultsToLowestSecuredPrice(t *testing.T) // GET form value "900000"
func TestEvaluateRefusesInconsistentEstimateSecret(t *testing.T)
func TestResolveShowsGroundsAndHashesReasons(t *testing.T)
func TestMilestoneHashesEvidence(t *testing.T)            // as civil/monitor1 args [T1,"1",hashText("site visit")]
```
- [ ] **Step 2: Run** — FAIL. **Step 3: Implement.** **Step 4: Run** — PASS.
- [ ] **Step 5: Commit** `git commit -m "pcbd-api: opening approvals and shares with threshold reveal, evaluation, award, complaints, milestones"`

### Task 13: System page, public navigation, coverage gate

**Files:**
- Create: `app/cmd/pcbd-api/system.go`, `web/templates/system.html`, test `system_test.go`
- Modify: `app/cmd/pcbd-api/ui/index.html` (header links "Sign in" `/login` and "System" `/system`; nothing else)

**Interfaces:**
- Produces:
  - Real `healthProbe` (interface from Task 9) `netHealth` dials TCP `127.0.0.1:{7050,8050,9050,10050,11050,12050,13050}` (1 s timeout) and reads `qscc GetChainInfo procurement` via `gw.Admin(org)` for `bppa,bcc,cag,acc,civil,lged`; results cached 5 s.
  - Deploy history file `deploy/history.json` (written by `.cd/deploy.sh`, Task 18): `[]deployment`, newest first; `type deployment struct{ SHA, Environment, Result string; Images map[string]string; Chaincode ccInfo; DeployedAt int64; CDRunURL, ChecksURL string; RolledBack []string }`; `type ccInfo struct{ Name, Version, Label string; Sequence int }`.
  - `GET /system` (public): version = `PCBD_VERSION` env or `development build`; current + previous deployment; orderers "5 of 7 up"; peer table with heights and "in sync" when max−min ≤ 1; links to CD run and commit checks.

- [ ] **Step 1: Write the failing tests**

```go
func TestSystemPagePublicShowsVersionAndHealth(t *testing.T) // PCBD_VERSION=40 hex → shown; fake probe 6/7 → "6 of 7"; heights table; checkPage
func TestSystemPageWithoutHistory(t *testing.T)              // "No deployment recorded yet (started by scripts/showcase.sh)"
func TestSystemPageShowsRollback(t *testing.T)               // history[0].Result "rolled-back", RolledBack ["portal","oracle"] → text present
func TestPublicDashboardLinksToLoginAndSystem(t *testing.T)
```
- [ ] **Step 2: Run** — FAIL. **Step 3: Implement.** **Step 4: Run** — PASS.
- [ ] **Step 5: Coverage gate** `cd app && go test -coverprofile=/tmp/c.out ./... && go tool cover -func=/tmp/c.out | tail -1` — total ≥ 84% (target ≥ 86%); `go test -cover ./cmd/pcbd-api/` ≥ 85%. Add tests where short, not exclusions.
- [ ] **Step 6: Live walk-through** on a dev network deployed with `network.sh deploy showcase` and the two oracles started as in `scripts/demo.sh` (portal flags `--timescale showcase`): do the journey once by hand through the browser, keyboard only for one form; note issues in the PR body.
- [ ] **Step 7: Commit; open PR 2** `git commit -m "pcbd-api: System page, public navigation"`; push `impl/portal-2-journey`; `gh pr create --fill`.

---

# Group 3 — Live journey test (PR `impl/portal-3-e2e`)

### Task 14: e2e harness for the portal (binaries, oracles, browser client)

**Files:**
- Create: `app/e2e/portal_helpers_test.go` (`//go:build integration`)

**Interfaces:**
- Consumes: `e2e_test.go` `repoRoot`, `env.height`, `peerUsers`; the `pcbd-api accounts init` CLI; `pcbd-oracle bank|ibas` flags (as in `scripts/demo.sh`, plus `ibas --start-block`).
- Produces:
  - `func buildBin(t *testing.T, root, pkg string) string` (`go build -o t.TempDir()/<name> ./cmd/<pkg>` in `app/`)
  - `type oracles struct{ BankURL, BankCA, ClientCert, ClientKey string }`; `func startOracles(t *testing.T, root, state string, startBlock uint64) oracles` — generates a client CA and a `pcbd-portal` client certificate in Go (`crypto/x509`, ECDSA P-256, CA key never written), writes them into `<state>/oracle-client/` (0600), starts `bank` on `127.0.0.1:18091` (`--perf-endorsers lged,bppa,cag`) and `ibas` on `127.0.0.1:18092` with `--state-dir <state>/oracle --allow-client pcbd-portal`, waits for `/healthz` (60 s), kills both in `t.Cleanup`.
  - `func startPortal(t *testing.T, root, state string, o oracles) (base string, creds map[string]string)` — `accounts init --state`, parse the sheet into identity→password, free port via `net.Listen` then close, run `pcbd-api --listen 127.0.0.1:<port> --network <root>/network --state <state> --timescale demo --bank-url … --bank-ca …`, wait for `/healthz` ok, stop in cleanup, copy its log to `.ci/artifacts/e2e-portal.log`.
  - `type browser struct{ t *testing.T; base string; c *http.Client /* own cookie jar */ }`; `func newBrowser(t, base string) *browser`; `(b) login(user, pw string)`; `(b) get(path string) string` (fails on non-200); `(b) act(path string, v url.Values) (txIDs []string, body string)` — GET the form, take `csrf`, POST with `Origin: base`, follow the 303 to `/done`, return every `class="txid"` value; fails the test with the error summary text on 4xx/5xx; `(b) actFail(path string, v url.Values, wantCode int, wantText string)`.

- [ ] **Step 1:** Write the helpers plus a smoke test `testPortalLogin(t, root)` (login as `lged-pe1`, inbox contains "Publish a new tender"; wrong password shows error summary). Run on a live dev network: `cd app && PCBD_E2E_REUSE=1 go test -tags integration -run TestLiveNetworkAndDemo/portal -timeout 20m ./e2e/` after temporarily calling it from the reuse branch — Expected: PASS.
- [ ] **Step 2: Commit** `git commit -m "e2e: portal harness (binaries, oracles with mTLS, browser client)"`

### Task 15: Whole journey through HTTP as separate accounts

**Files:**
- Create: `app/e2e/portal_test.go` (`//go:build integration`)
- Modify: `app/e2e/e2e_test.go` (call `portalJourney(t, root)` after `scenarios` and before `faultTolerance`, in both the normal and the reuse path)

**Interfaces:**
- Produces: `func portalJourney(t *testing.T, root string)` — bounded by a 20 min context; every step a `t.Run` so the CI log shows where it stopped.

Journey (demotime: day 5 s, grace 2 s, reveal window 180 s; prices chosen so bidder1 wins):
1. Start oracles (`startBlock` = current height of `bppa/Admin`, so IBAS does not pay older scenario milestones) and the portal.
2. `lged/pe1` publish T: RFQ, estimate 1000000, bidSecurity 10000, minBidders 3, periodDays 12 (closing ≈ 60 s). `bppa/registrar1` register-key T.
3. `bppa/bidder1` bid 900000 + guarantee-request; `bppa/bidder2` bid 950000 + guarantee-request; `bppa/bidder1` `simulate` (B003-B005 at 950000/1040000/1090000 with guarantees). `bb/bank1` approves both requests.
4. While T is open: publish W (periodDays 20), register-key W, `bppa/bidder2` bid W then withdraw W, `lged/pe1` amend W (extendDays 1); assert W audit page lists `BidWithdrawn` and `TenderAmended`.
5. Anti-goal check: `bppa/bidder1` GET `/tenders/T` lacks `B002`; anonymous GET `/api/tenders/T/bids` has `"count":5` and no `bidderID`.
6. Wait closing+grace; `lged/pe1` close T. `actFail` `simulate` T → 400 "Bidding closed at".
7. Wait opening+grace; approve-opening as `lged/toc1`, `bppa/toc-bppa`, `cag/toc-cag` → status OPENED.
8. `bppa/bidder1` reveal → `REVEALED`; share as `lged/toc1`, `acc/toc-acc`, `bcc/toc-bcc` → the third returns 4 tx IDs (B002-B005 revealed).
9. `lged/tec1` evaluate (default milestones "900000") → EVALUATED, winner B001; `lged/hope1` approve-award → AWARD_PROPOSED.
10. `bppa/bidder2` complaint → UNDER_REVIEW; `bppa/panel1` resolve DISMISSED → AWARD_PROPOSED.
11. Wait standstill+grace; `lged/pe1` finalize-award → AWARDED; `bb/bank1` performance 90000 → CONTRACTED.
12. `lged/eng1` and `civil/monitor1` milestone 1 → poll ledger (as `civil/public`, 60 s) until milestone 1 PAID.
13. `bppa/registrar1` debar B005 for 1 day (after the tender, so no scenario overlaps).
14. Final assertions via a `civil/public` session: T CONTRACTED, winner B001, price 900000, milestone 1 PAID; `/tenders/T/audit` contains ≥ 20 tx IDs incl. `PaymentRecorded`; `/system` shows "7 of 7"; every confirmation's signer equals the acting identity.

- [ ] **Step 1: Write the test** as above (step texts become `t.Run` names).
- [ ] **Step 2: Run live** `cd app && go test -tags integration -run TestLiveNetworkAndDemo -timeout 60m ./e2e/` — Expected: PASS; journey wall time ≤ 8 min (log it with `t.Logf`). If over 8 min, shorten periodDays (min RFQ 7) rather than raising timeouts.
- [ ] **Step 3: Commit; open PR 3** `git commit -m "e2e: whole tender journey through the portal as separate accounts"`; push; `gh pr create --fill`. CI stage 5 is the proof; `INTEGRATION_TIMEOUT_MIN=60` stays unless the CI log shows < 10 min headroom (then raise to 75 in `.ci/config` with a dated comment).

---

# Group 4 — Continuous deployment (PR `impl/portal-4-cd`)

### Task 16: Generic `DEPLOY_RUNNER` and `IMAGES` in the dotclaude CD template

**Files (repo `~/dotclaude`, committed there, not pushed):**
- Modify: `claude/templates/cd/config`, `claude/templates/cd/cd.yml`, `claude/templates/cd/deploy.yml`, `docs/CD.md` (new section "Several images and self-hosted deploy runners" + table rows)

**Interfaces:**
- Produces (defaults keep today's behaviour byte-for-byte in effect):
  - `.cd/config` `DEPLOY_RUNNER=` comma-separated runner labels, each `^[A-Za-z0-9_.-]+$`; empty → `ubuntu-latest`.
  - `.cd/config` `IMAGES=` space-separated `name=Dockerfile:context[:target]`, name `^[a-z0-9][a-z0-9-]{0,39}$`, no `..`, Dockerfile must exist; empty → today's single image from `DOCKERFILE`/`DOCKER_CONTEXT`. With IMAGES, images are `ghcr.io/<owner>/<repo>/<name>:<sha>`; `docker build --target` when given.
  - `cd.yml` `prepare` outputs `runner` (JSON array, e.g. `["self-hosted","procurechain-staging"]`) and passes it to both deploy calls; `publish` builds/pushes every image (skip existing tag as today); build and publish stay on `ubuntu-latest`.
  - `deploy.yml` `workflow_call` input `runner` (string, default `'["ubuntu-latest"]'`), `runs-on: ${{ fromJSON(inputs.runner) }}`; resolves each image digest into `IMAGE_REF_<NAME>` (upper-case, `-` → `_`), e.g. `IMAGE_REF_CHAINCODE_SHOWCASE`; IMAGES without `.cd/deploy.sh` fails with "IMAGES needs a .cd/deploy.sh (remote.sh deploys one container)"; the `.cd/deploy.sh` step additionally gets `GH_TOKEN: ${{ github.token }}` and `ACTOR` so the script can pull private images.
- [ ] **Step 1:** Make the edits. **Step 2: Verify** `actionlint ~/dotclaude/claude/templates/cd/cd.yml ~/dotclaude/claude/templates/cd/deploy.yml` — no findings; `grep -c ubuntu-latest` unchanged for the build/publish jobs; with an empty IMAGES/DEPLOY_RUNNER the rendered parse yields the old image name (dry-run the parse snippet in bash against a sample config and against an empty one; record both outputs in the commit message body).
- [ ] **Step 3: Commit in ~/dotclaude** `git -C ~/dotclaude add claude/templates/cd docs/CD.md && git -C ~/dotclaude commit -m "CD template: DEPLOY_RUNNER (deploy job runner labels) and IMAGES (several images, IMAGE_REF_<NAME>)"`. Do **not** push. Then `bash ~/dotclaude/install.sh` and check `diff -r ~/dotclaude/claude/templates/cd ~/.claude/templates/cd` is empty.

### Task 17: Project CD files, Dockerfiles, `.cd/config`

**Files:**
- Create: `.github/workflows/cd.yml`, `.github/workflows/deploy.yml`, `.cd/remote.sh` (identical copies of `~/.claude/templates/cd/`), `.cd/config`, `app/portal.Dockerfile`, `app/oracle.Dockerfile`, `app/.dockerignore`

**Interfaces:**
- Produces:
  - `.cd/config`: `APP_PORT=8090`, `HEALTH_PATH=/healthz`, `HEALTH_TIMEOUT_S=120`, `DEPLOY_RUNNER=self-hosted,procurechain-staging`, `IMAGES=portal=app/portal.Dockerfile:app oracle=app/oracle.Dockerfile:app chaincode=chaincode/Dockerfile:chaincode chaincode-showcase=chaincode/Dockerfile:chaincode:showcase`, `RUNTIME_SECRETS=`, `PRODUCTION_AUTO=false`.
  - `app/portal.Dockerfile`: build `./cmd/pcbd-api` with the same pinned `golang:1.27.3-alpine3.24@sha256:…` as `chaincode/Dockerfile`, `CGO_ENABLED=0 -trimpath -ldflags="-s -w"`; runtime `gcr.io/distroless/static-debian12:nonroot@sha256:<pin>` (resolve the digest with `docker buildx imagetools inspect`); `ENTRYPOINT ["/pcbd-api"]`; `EXPOSE 8090`.
  - `app/oracle.Dockerfile`: same pattern for `./cmd/pcbd-oracle`.
  - `app/.dockerignore`: `bin/`, `e2e/`, `**/*_test.go`, `**/testdata`, `.env*`.
- [ ] **Step 1:** `diff` each workflow/remote.sh against the template — identical. **Step 2:** `docker build -f app/portal.Dockerfile app && docker build -f app/oracle.Dockerfile app` succeed; `docker run --rm <portal> --help` exits with the flag usage. `hadolint` is CI's job (stage 1).
- [ ] **Step 3: Commit** `git commit -m "cd: pipeline from the dotclaude template, portal and oracle images, .cd/config"`

### Task 18: `.cd/deploy.sh`, `.cd/smoke.sh`, showcase compose, prebuilt chaincode image, runbook

**Files:**
- Create: `.cd/deploy.sh`, `.cd/smoke.sh`, `deploy/showcase-compose.yaml`, `app/cdtest/deploy_test.go` (package `cdtest`, no build tag — runs in CI stage 2), `docs/DEPLOYMENT.md`
- Modify: `network/scripts/deploy-cc.sh` (section 1: `CC_IMAGE_REF`)

**Interfaces:**
- Produces:
  - `deploy-cc.sh`: if `CC_IMAGE_REF` is set it must match `@sha256:[0-9a-f]{64}$`; then `docker pull "$CC_IMAGE_REF"`, `docker tag "$CC_IMAGE_REF" procurechain-ccaas:$MODE`, `IMG_ID` from it, no local build. Unset → today's behaviour.
  - `deploy/showcase-compose.yaml` (project `pcbd-showcase`): services `portal`, `bank`, `ibas`; `image: ${PORTAL_IMAGE:?}` / `${ORACLE_IMAGE:?}`; `network_mode: host` (peers, IPFS and oracles are on 127.0.0.1); `read_only: true`; `user: "${SHOWCASE_UID:?}:${SHOWCASE_GID:?}"`; `cap_drop: [ALL]`; `no-new-privileges`; `restart: unless-stopped`; volumes `${NETWORK_DIR:?}/organizations:/network/organizations:ro`, portal `${STATE_DIR:?}:/state`, oracles `${STATE_DIR}/oracle:/state/oracle` and `${STATE_DIR}/oracle-client:/client:ro`; portal command `--listen 127.0.0.1:8090 --network /network --state /state --timescale showcase --bank-url https://127.0.0.1:8091`; env `PCBD_VERSION=${PCBD_VERSION:-}`, `PCBD_IPFS_API=http://127.0.0.1:5001`; bank `bank --listen 127.0.0.1:8091 --network /network --as bb/bank1 --state-dir /state/oracle --client-ca /client/ca.crt --allow-client pcbd-portal --perf-endorsers lged,bppa,cag`; ibas same on 8092 as `finance/ibas1`.
  - Showcase settings file `~/.procurechain-showcase/showcase.env` (written by `showcase.sh start`, parsed with `grep`/`sed`, never sourced): `NETWORK_DIR`, `STATE_DIR`, `COMPOSE_FILE`, `SHOWCASE_UID`, `SHOWCASE_GID`. Override path with `PCBD_SHOWCASE_ENV` (tests).
  - `.cd/deploy.sh` (inputs from deploy.yml: `ENVIRONMENT`, `VERSION`, `IMAGE_REF_PORTAL`, `IMAGE_REF_ORACLE`, `IMAGE_REF_CHAINCODE_SHOWCASE`, `GH_TOKEN`, `ACTOR`, `GITHUB_SERVER_URL`, `GITHUB_REPOSITORY`, `GITHUB_RUN_ID`, `HEALTH_TIMEOUT_S`):
    1. `ENVIRONMENT=production` → exit 1 "production host not provisioned; see docs/DEPLOYMENT.md".
    2. Every ref must match `^ghcr\.io/[a-z0-9._/-]+@sha256:[0-9a-f]{64}$`.
    3. `docker login ghcr.io` with `GH_TOKEN` on stdin; pull the three refs; logout.
    4. `prev` = `history.json[0]` (may be absent).
    5. If chaincode ref ≠ prev's: `CC_IMAGE_REF=<ref> "$NETWORK_DIR/scripts/deploy-cc.sh" showcase`; capture `chaincode label:` and `deploying sequence N` / `already committed at sequence N` lines into `ccInfo`.
    6. If portal or oracle ref ≠ prev's: `docker compose -f "$COMPOSE_FILE" up -d` with the new refs and `PCBD_VERSION=$VERSION`.
    7. Health: poll `curl -fsS http://127.0.0.1:8090/healthz` up to `HEALTH_TIMEOUT_S`; body must be exactly the Task 6 ok body. Then `APP_URL=http://127.0.0.1:8090 VERSION=$VERSION bash .cd/smoke.sh`.
    8. Failure attribution and rollback (spec §10.3): portal does not answer or smoke fails while the ledger is ok → put prev portal+oracle refs back (`compose up -d`), result `rolled-back`, `RolledBack=["portal","oracle"]`; healthz answers `"ledger":"unavailable"` and the chaincode changed in this run → `CC_IMAGE_REF=<prev chaincode> deploy-cc.sh showcase` (Fabric commits it at the next sequence), `RolledBack` gets `chaincode` (plus portal/oracle if they changed too); no prev → result `failed`, nothing to roll back. Re-check health after a rollback and print the outcome. Any failure exits 1.
    9. Append to `$STATE_DIR/deploy/history.json` (jq, temp + mv, 0600, keep 20): sha, environment, result, images (portal/oracle/chaincode refs), chaincode ccInfo, deployedAt, `CDRunURL=$GITHUB_SERVER_URL/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID`, `ChecksURL=$GITHUB_SERVER_URL/$GITHUB_REPOSITORY/commit/$VERSION/checks`.
    Never echo `GH_TOKEN`; `set -euo pipefail`; shellcheck-clean.
  - `.cd/smoke.sh`: `APP_URL` required; with `curl --max-time 10 --retry 5 --retry-all-errors`: `GET /login` 200 contains `Sign in`; `GET /api/tenders` 200 starts with `[`; `GET /system` contains `$VERSION` when set. Prints `smoke: all checks passed`.
  - `docs/DEPLOYMENT.md`: pipeline diagram; environments `staging` (variable `APP_URL=http://127.0.0.1:8090`) and `production` (documented, not provisioned; manual promotion only); **manual, owner-approved** self-hosted runner registration: dedicated local user `procurechain` who also owns the showcase (network checkout, state dir) and is in the `docker` group (root-equivalent: stated plainly), runner download only after the owner approves it (verify the published SHA-256), `./config.sh --url https://github.com/mahi-chan/assignment --labels procurechain-staging --name procurechain-pc` (repository-level runner, private repo, only the CD deploy job targets these labels, CI uses GitHub-hosted runners), `./svc.sh install procurechain`; rollback by hand (`project.py deploy assignment staging <older sha>`); breaking chaincode changes need `showcase.sh reset` (§10.2); scalability story §7.8; Cloudflare Access as the stronger gate (§10.8).

- [ ] **Step 1: Write the failing tests** `app/cdtest/deploy_test.go` — each test builds a temp dir with fake `docker`, `curl` and `$NETWORK_DIR/scripts/deploy-cc.sh` (bash stubs that append their argv and relevant env to `calls.log` and take their behaviour from env such as `FAKE_HEALTH=ok|nonet|ledger-down`), a `showcase.env`, a prior `history.json`, and runs `bash .cd/deploy.sh` with `PATH=<fakes>:$PATH`:

```go
func TestDeployHealthyRecordsHistory(t *testing.T)                 // exit 0; history[0].SHA==VERSION, Result "deployed", Images["portal"]==ref; history mode 0600
func TestPortalUnhealthyRollsBackPortalAndOracleOnly(t *testing.T) // exit 1; last compose call has PORTAL_IMAGE=prev; deploy-cc.sh called once; RolledBack ["portal","oracle"]
func TestLedgerDownAfterChaincodeChangeRollsBackChaincode(t *testing.T) // deploy-cc.sh called twice, 2nd with CC_IMAGE_REF=prev; RolledBack contains "chaincode"
func TestUnchangedChaincodeIsNotRedeployed(t *testing.T)
func TestFirstDeployFailureHasNothingToRollBack(t *testing.T)       // Result "failed"
func TestRefusesProductionAndTagRefs(t *testing.T)                  // ENVIRONMENT=production → exit 1; ref ":latest" → exit 1, no docker pull
func TestTokenNeverPrinted(t *testing.T)                            // GH_TOKEN=secret-xyz absent from combined output and calls.log argv
```
- [ ] **Step 2: Run** `cd app && go test ./cdtest/` — FAIL (no deploy.sh).
- [ ] **Step 3: Implement** `deploy-cc.sh` change, compose file, `deploy.sh`, `smoke.sh`, runbook.
- [ ] **Step 4: Run** `cd app && go test ./cdtest/` — PASS; `bash -n .cd/*.sh`; `.claude/test-cmd` — PASS.
- [ ] **Step 5: Live check (local, no GitHub):** with a running showcase (Task 19 can come first if preferred) build images locally, push nothing, and run `.cd/deploy.sh` with refs from `docker inspect --format '{{index .RepoDigests 0}}'` of a local registry (`registry:2` on 127.0.0.1:5000) — note the regex in step 2 accepts only ghcr; for this check export `PCBD_DEPLOY_ALLOW_REGISTRY=127.0.0.1:5000` (test-only override, documented in the script header) — Expected: deployed; then a broken portal image (`--entrypoint false`) → rolled back, System page shows it.
- [ ] **Step 6: Commit; open PR 4** `git commit -m "cd: staging deploy on the self-hosted runner with health checks and per-component rollback"`; push; `gh pr create --fill`. In the PR body list the owner's manual steps: approve and perform the runner download/registration (docs/DEPLOYMENT.md), create environments (`project.py` creates them, or `gh api -X PUT repos/mahi-chan/assignment/environments/staging`), set `APP_URL` for staging.

---

# Group 5 — Showcase kit (PR `impl/portal-5-showcase`)

### Task 19: `scripts/showcase.sh`

**Files:**
- Create: `scripts/showcase.sh` (its self-test is the `selftest` command), `app/cdtest/showcase_test.go`

**Interfaces:**
- Produces: `scripts/showcase.sh start|stop|status|link|reset|reset-passwords|selftest`; home `PCBD_SHOWCASE_HOME` (default `~/.procurechain-showcase`), state `$HOME_DIR/state`.
  - `start`: prerequisites (docker, jq, openssl, curl, Fabric binaries as `demo.sh` checks); create `$HOME_DIR` and `state` 0700; write `showcase.env` (Task 18 keys); if network containers exist → `docker start` them (`docker ps -aq --filter network=pcbd`), else `network.sh up`, `channel`, `enroll`, `deploy showcase`, then (idempotent, as `scripts/demo.sh` does) `RegisterProcuringEntity LGEDMSP` and `RegisterBidder B001..B005` with each bidder's certificate fingerprint via `app/bin/pcbd`; oracle client CA + `pcbd-portal` client cert into `state/oracle-client` (openssl, as demo.sh; CA key deleted at once); `pcbd-api accounts init --state` if `accounts.json` is missing (prints the sheet path); images: last deployed refs from `state/deploy/history.json` if present, else build `procurechain-portal:local` and `procurechain-oracle:local` from the Dockerfiles; `docker compose -f deploy/showcase-compose.yaml up -d`; wait `/healthz`; record an initial history entry `Result "started"` if none; start the tunnel if `cloudflared` is installed (else print the manual, owner-approved install note and the local URL).
  - `link`: start `cloudflared tunnel --no-autoupdate --url http://127.0.0.1:8090` in the background if not running (pid in `state/tunnel.pid`, log `state/tunnel.log` 0600), print the first `https://[a-z0-9-]+\.trycloudflare\.com` from the log (wait ≤ 30 s).
  - `status`: containers up (orderers of 7, peers of 6, portal, bank, ibas), `/healthz` body, tunnel URL or "no tunnel", current deployed SHA.
  - `stop`: kill tunnel; `docker compose ... stop`; `docker stop` the network containers (volumes and ledger kept).
  - `reset`: requires `--yes` or typing `RESET`; stop; `network.sh down`; delete `state` except nothing (everything goes, incl. accounts); print "run start again". `reset-passwords`: `pcbd-api accounts reset-passwords` inside the portal container (or the local binary) and print the new sheet path.
  - `selftest`: checks `tunnel_url` (the log parser) against two sample cloudflared log lines and `parse_env` against a sample file; prints `selftest: ok`.
- [ ] **Step 1: Write the failing test** `app/cdtest/showcase_test.go`: `TestShowcaseSelftest` runs `bash scripts/showcase.sh selftest` → output `selftest: ok`; `TestShowcaseUsage` → no args prints the six commands and exits 2.
- [ ] **Step 2: Run** `cd app && go test ./cdtest/ -run Showcase` — FAIL. **Step 3: Implement.** **Step 4: Run** — PASS.
- [ ] **Step 5: Live check:** `scripts/showcase.sh start` on a clean machine state, `status`, sign in with the sheet, `stop`, `start` again (sessions and tenders survive), `reset --yes`. With cloudflared installed only after the owner approved the download: `link` prints a working HTTPS URL that serves `/login` with `Secure` cookies.
- [ ] **Step 6: Commit** `git commit -m "scripts: showcase.sh start/stop/status/link/reset/reset-passwords"`

### Task 20: Demo guide, README, TASKS

**Files:**
- Create: `docs/DEMO_GUIDE.md`
- Modify: `README.md` (or create a short one at the repo root if absent: what the portal is, `showcase.sh start`, links to the two docs), `TASKS.md`

**Interfaces:**
- Produces `docs/DEMO_GUIDE.md` sections: 1) before the session (start, `status`, `link`, send the link; print the account sheet; one browser per role is unnecessary — sign out/in, or use a private window for the second bidder); 2) the 15–20 minute walkthrough as a table: minute, account, page, what to click, what to say (blockchain point being shown), what appears (tx ID, audit trail) — following Task 15's order with showcase timings (RFQ default period 10 rule days = 3 min 20 s + 30 s slack; opening 1 day = 20 s later; standstill 7 days = 2 min 20 s; reveal window 10 min); 3) account sheet template (Organisation | Role | Username | Password | Signs as) with the custodial note; 4) talking points: custodial gateway and why production uses smart cards/HSM, BFT (stop two orderers live: `docker stop orderer.ord-acc.pcbd.bd orderer.ord-bcc.pcbd.bd`, show the System page "5 of 7"), CD (merge → CI → CD run → System page SHA/digests; rollback history); 5) plan B: tunnel down → screen share of `http://127.0.0.1:8090`; network broken → `showcase.sh reset --yes && start` (≈ 6 min); last resort `scripts/demo.sh` output; 6) after the session: `reset-passwords`, `stop`.
- [ ] **Step 1:** Write the docs; check every command in them by running it once (or `--help`).
- [ ] **Step 2:** TASKS.md: move the portal/CD items to Done with PR numbers, add Open questions for anything left (runner registration pending owner approval; cloudflared install pending owner approval).
- [ ] **Step 3: Commit; open PR 5** `git commit -m "docs: demo guide, README and TASKS for the client portal showcase"`; push; `gh pr create --fill`.

---

## Self-review (done while writing)

1. **Spec coverage.** §2.1 portal + inbox → Tasks 4-8; §2.2 every journey step → Tasks 10-12 (publish, seal+submit, bank guarantee, close, approvals and shares, reveal, evaluation, award approval, complaint + decision, finalise award, performance security, milestones, IBAS automatic, public record; amend, withdraw, debar) and proven live in Task 15; §2.3 chaincode errors → Task 9; §2.4 public pages unchanged + links → Task 13; §2.5 System page → Task 13 (+ history from Task 18); §2.6 CD → Tasks 16-18; §2.7 tunnel → Task 19; §2.8 kit → Tasks 19-20; §4 anti-goals → Global Constraints, Review Focus, Task 15 step 5; §7.1 accounts/lockout/timeouts → Tasks 3-4; §7.4 time scale → Task 1; §7.5 custodial salts/shares → Tasks 10-12; §7.6 deployment units, rollback → Tasks 17-18; §8 testing incl. automated a11y without Node → Task 5 `checkPage`; §10.1-10.8 → Tasks 16, 18 (10.2, 10.3), 3/6 (10.4), 8 (10.5), 3 (10.6), 11 (10.7), 4/18 (10.8).
2. **Spec gaps found and resolved here:** (a) chaincode showcase image needs a different Go tag than the production image, but `IMAGES` is `name=Dockerfile:context` → optional `:target` field and a `showcase` Dockerfile target; (b) the deploy job runs in a fresh runner checkout, but the live network's TLS/MSP material lives in the showcase checkout → `showcase.env` records `NETWORK_DIR`/`STATE_DIR`, and the dedicated `procurechain` user owns both the showcase and the runner (otherwise it could not read 0600 keys); (c) the template's smoke-test rollback only covers the SSH target → `.cd/deploy.sh` runs the smoke test itself before declaring success; (d) bank-oracle-issued guarantees return no tx ID → confirmation shows oracle and chain references and points to the audit trail, which has the tx ID; (e) inbox "has this TOC member approved?" → `openingMSPs` (one TOC account per org); (f) simulated bids must be revealed for evaluation to proceed → the TOC threshold reveal handles every sealed bid; (g) showcase reveal window not fixed by the spec → 600 s, grace 5 s; (h) tunnel traffic all comes from loopback → `Cf-Connecting-Ip` trusted only from loopback; (i) container access to peers on 127.0.0.1 → `network_mode: host`; (j) `cmd/pcbd` crypto flows live in `package main` → the key-trust code moves to `internal/procure` (Task 7) instead of being duplicated.
3. **Type consistency** checked: `fabric.TxResult` (Task 2) used by `gateway.Submit` (6), `confirmation.Txs` (9); `stateDir.path/writeJSON` (3) used by 4, 10-12; `tocHolders`, `simulatedBidders` (3) used by 10-12; `bankAPI` (11) used by `simulate` (11); `healthProbe` declared in Task 9 (used by `awaitPeers`), implemented in Task 13. `/healthz` bodies (6) used by `deploy.sh` (18); `history.json`/`deployment` (13) written by 18 and 19.
4. **Review Focus** items each have a test in their owning task (1 → Task 11 `TestBidDoubleSubmitRefused`; 2 → Tasks 3, 8, 9; 3 → Tasks 4, 11; 4 → Task 9, 11; 5 → Task 4).
5. **Proportion:** signatures, rules and assertions only; bodies left to the implementer except the inbox rule table and the deploy rollback rules, which the tests alone would not determine.

## Risks

- **Wall time in CI:** the journey adds ~6-8 min to stage 5 on a 2-vCPU runner; mitigated by demotime and doing tender W while T is open. Watch the 60 min budget.
- **Cross-peer lag:** the next account reads through another org's peer; `awaitPeers` (≤ 15 s) covers it; if CI flakes, the e2e browser polls the page before acting (never raise sleeps blindly).
- **Custodial threat model:** whoever controls the PC controls every demo identity (documented, §10.4); the portal must stay on 127.0.0.1 behind the tunnel.
- **Self-hosted runner is root-equivalent via the docker group;** only the deploy job may target it; owner approval needed for registration.
- **Template change ripples to other dotclaude projects:** defaults must stay identical; Task 16 verifies with an empty config before committing.
- **`deploy-cc.sh` runs from the showcase checkout, not the deployed commit:** network scripts are infrastructure (spec §7.6); a change to them needs `git pull` in the showcase checkout or `showcase.sh reset`, stated in DEPLOYMENT.md.
- **Coverage floor 84%:** much new code; each task carries its tests, Task 13 gates it.
