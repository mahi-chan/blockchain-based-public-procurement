// Package cdtest exercises .cd/deploy.sh against stubbed docker, curl and deploy-cc.sh (no network, no Docker).
package cdtest

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	digestA = "ghcr.io/o/r/portal@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	digestB = "ghcr.io/o/r/portal@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	oracleA = "ghcr.io/o/r/oracle@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	oracleB = "ghcr.io/o/r/oracle@sha256:2222222222222222222222222222222222222222222222222222222222222222"
	ccA     = "ghcr.io/o/r/chaincode-showcase@sha256:3333333333333333333333333333333333333333333333333333333333333333"
	ccB     = "ghcr.io/o/r/chaincode-showcase@sha256:4444444444444444444444444444444444444444444444444444444444444444"
)

const dockerStub = `#!/bin/bash
echo "docker $* PORTAL_IMAGE=${PORTAL_IMAGE:-} ORACLE_IMAGE=${ORACLE_IMAGE:-}" >>"$FAKE_DIR/calls.log"
[ "$1" = login ] && cat >/dev/null
[ "$1 $2" = "compose -f" ] && echo "${PORTAL_IMAGE}" >"$FAKE_DIR/portal.current"
exit 0
`

// deploy-cc.sh stub: records CC_IMAGE_REF, remembers the live chaincode, prints the lines the real script prints.
const ccStub = `#!/bin/bash
echo "deploy-cc $* CC_IMAGE_REF=$CC_IMAGE_REF" >>"$FAKE_DIR/calls.log"
[ "${FAKE_CC_FAIL:-}" = all ] && { echo "ERROR: commit failed" >&2; exit 1; }
echo "$CC_IMAGE_REF" >"$FAKE_DIR/cc.current"
echo "==> chaincode label: procurechain_1.0_showcase_abc123"
echo "==> committed sequence 2 (version 1.0); deploying sequence 3"
`

// curl stub: the portal is "bad" while FAKE_BAD is the live portal or chaincode image; FAKE_HEALTH says how.
const curlStub = `#!/bin/bash
out="" w="" url="" f=""
while [ $# -gt 0 ]; do case "$1" in -o) out=$2; shift;; -w) w=$2; shift;; -f|-fsS) f=1;; http*) url=$1;; esac; shift; done
cur="$(cat "$FAKE_DIR/portal.current" 2>/dev/null) $(cat "$FAKE_DIR/cc.current" 2>/dev/null)"
mode=ok
[ -n "${FAKE_BAD:-}" ] && [[ "$cur" == *"$FAKE_BAD"* ]] && mode=$FAKE_HEALTH
code=200 body=""
case "$url" in
*/healthz)
  case "$mode" in
  nonet) exit 7 ;;
  ledger-down) code=503 body='{"status":"degraded","ledger":"unavailable"}' ;;
  *) body='{"status":"ok","ledger":"ok"}' ;;
  esac ;;
*/login) body="Sign in"; [ "$mode" = smoke-fail ] && body=oops ;;
*/api/tenders) body="[]" ;;
*/system) body="version $VERSION_SHOWN" ;;
esac
if [ -n "$out" ]; then printf '%s' "$body" >"$out"; else printf '%s' "$body"; fi
[ -n "$w" ] && printf '%s' "$code"
if [ -n "$f" ] && [ "$code" -ge 400 ]; then exit 22; fi
exit 0
`

type env struct {
	t    *testing.T
	dir  string
	vars []string
}

type entry struct {
	SHA, Environment, Result string
	Images                   map[string]string
	Chaincode                struct {
		Label    string
		Sequence int
	}
	RolledBack []string
}

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// setup builds the fake host. prev, if non-nil, is written as history.json[0].
func setup(t *testing.T, prev *entry) *env {
	t.Helper()
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not installed")
		}
	}
	d := t.TempDir()
	bin := filepath.Join(d, "bin")
	write(t, filepath.Join(bin, "docker"), dockerStub, 0o755)
	write(t, filepath.Join(bin, "curl"), curlStub, 0o755)
	write(t, filepath.Join(d, "net/scripts/deploy-cc.sh"), ccStub, 0o755)
	write(t, filepath.Join(d, "compose.yaml"), "name: x\n", 0o644)
	write(t, filepath.Join(d, "showcase.env"), "NETWORK_DIR="+d+"/net\nSTATE_DIR="+d+"/state\nCOMPOSE_FILE="+d+"/compose.yaml\nSHOWCASE_UID=1000\nSHOWCASE_GID=1000\n", 0o600)
	if prev != nil {
		b, _ := json.Marshal([]*entry{prev})
		write(t, filepath.Join(d, "state/deploy/history.json"), string(b), 0o600)
		write(t, filepath.Join(d, "portal.current"), prev.Images["portal"], 0o644)
		write(t, filepath.Join(d, "cc.current"), prev.Images["chaincode"], 0o644)
	}
	root, _ := filepath.Abs("../..")
	return &env{t: t, dir: d, vars: []string{
		"PATH=" + bin + ":" + os.Getenv("PATH"), "HOME=" + d, "FAKE_DIR=" + d,
		"PCBD_SHOWCASE_ENV=" + d + "/showcase.env", "HEALTH_TIMEOUT_S=1", "HEALTH_INTERVAL_S=0.1",
		"ENVIRONMENT=staging", "VERSION=v2", "VERSION_SHOWN=v2", "ACTOR=bot", "GH_TOKEN=secret-xyz",
		"IMAGE_REF_PORTAL=" + digestB, "IMAGE_REF_ORACLE=" + oracleB, "IMAGE_REF_CHAINCODE_SHOWCASE=" + ccB,
		"GITHUB_SERVER_URL=https://github.com", "GITHUB_REPOSITORY=o/r", "GITHUB_RUN_ID=7", "ROOT=" + root,
	}}
}

func (e *env) run(extra ...string) (string, int) {
	e.t.Helper()
	cmd := exec.Command("bash", filepath.Join(e.root(), ".cd/deploy.sh"))
	cmd.Env = append(e.vars, extra...)
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		e.t.Fatal(err)
	}
	return string(out), code
}

func (e *env) root() string { r, _ := filepath.Abs("../.."); return r }

func (e *env) calls() []string {
	b, _ := os.ReadFile(filepath.Join(e.dir, "calls.log"))
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func (e *env) count(prefix string) (n int, last string) {
	for _, c := range e.calls() {
		if strings.HasPrefix(c, prefix) {
			n++
			last = c
		}
	}
	return
}

func (e *env) history() []entry {
	e.t.Helper()
	p := filepath.Join(e.dir, "state/deploy/history.json")
	st, err := os.Stat(p)
	if err != nil {
		e.t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		e.t.Errorf("history mode %v, want 0600", st.Mode().Perm())
	}
	b, _ := os.ReadFile(p)
	var h []entry
	if err := json.Unmarshal(b, &h); err != nil {
		e.t.Fatal(err)
	}
	return h
}

func prevEntry() *entry {
	return &entry{SHA: "v1", Environment: "staging", Result: "deployed",
		Images: map[string]string{"portal": digestA, "oracle": oracleA, "chaincode": ccA}}
}

func TestDeployHealthyRecordsHistory(t *testing.T) {
	e := setup(t, prevEntry())
	out, code := e.run()
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	h := e.history()
	if len(h) != 2 || h[0].SHA != "v2" || h[0].Result != "deployed" || h[0].Images["portal"] != digestB || h[0].Chaincode.Sequence != 3 {
		t.Errorf("history: %+v", h)
	}
	if n, _ := e.count("deploy-cc"); n != 1 {
		t.Errorf("deploy-cc calls = %d, want 1", n)
	}
}

func TestPortalUnhealthyRollsBackPortalAndOracleOnly(t *testing.T) {
	e := setup(t, prevEntry())
	e.vars = append(e.vars, "IMAGE_REF_CHAINCODE_SHOWCASE="+ccA)
	out, code := e.run("FAKE_BAD="+digestB, "FAKE_HEALTH=nonet")
	if code != 1 {
		t.Fatalf("exit %d: %s", code, out)
	}
	_, last := e.count("docker compose")
	if !strings.Contains(last, "PORTAL_IMAGE="+digestA) || !strings.Contains(last, "ORACLE_IMAGE="+oracleA) {
		t.Errorf("last compose call: %s", last)
	}
	if n, _ := e.count("deploy-cc"); n != 0 {
		t.Errorf("chaincode unchanged but deploy-cc ran %d times", n)
	}
	h := e.history()
	if h[0].Result != "rolled-back" || strings.Join(h[0].RolledBack, ",") != "portal,oracle" || h[0].Images["portal"] != digestA {
		t.Errorf("entry: %+v", h[0])
	}
}

func TestSmokeFailureRollsBackPortal(t *testing.T) {
	e := setup(t, prevEntry())
	_, code := e.run("FAKE_BAD="+digestB, "FAKE_HEALTH=smoke-fail")
	if code != 1 || strings.Join(e.history()[0].RolledBack, ",") != "portal,oracle" {
		t.Errorf("exit %d, entry %+v", code, e.history()[0])
	}
}

func TestLedgerDownAfterChaincodeChangeRollsBackChaincode(t *testing.T) {
	e := setup(t, prevEntry())
	out, code := e.run("FAKE_BAD="+ccB, "FAKE_HEALTH=ledger-down")
	if code != 1 {
		t.Fatalf("exit %d: %s", code, out)
	}
	n, last := e.count("deploy-cc")
	if n != 2 || !strings.HasSuffix(last, "CC_IMAGE_REF="+ccA) {
		t.Errorf("deploy-cc calls %d, last %q", n, last)
	}
	h := e.history()[0]
	if h.Result != "rolled-back" || !strings.Contains(strings.Join(h.RolledBack, ","), "chaincode") || h.Images["chaincode"] != ccA {
		t.Errorf("entry: %+v", h)
	}
}

func TestUnchangedChaincodeIsNotRedeployed(t *testing.T) {
	e := setup(t, prevEntry())
	e.vars = append(e.vars, "IMAGE_REF_CHAINCODE_SHOWCASE="+ccA)
	if out, code := e.run(); code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if n, _ := e.count("deploy-cc"); n != 0 {
		t.Errorf("deploy-cc ran %d times", n)
	}
	if n, _ := e.count("docker compose"); n != 1 {
		t.Errorf("compose calls = %d, want 1", n)
	}
}

func TestFirstDeployFailureHasNothingToRollBack(t *testing.T) {
	e := setup(t, nil)
	out, code := e.run("FAKE_BAD="+digestB, "FAKE_HEALTH=nonet")
	if code != 1 || !strings.Contains(out, "nothing to roll back") {
		t.Fatalf("exit %d: %s", code, out)
	}
	h := e.history()[0]
	if h.Result != "failed" || len(h.RolledBack) != 0 {
		t.Errorf("entry: %+v", h)
	}
}

func TestRefusesProductionAndTagRefs(t *testing.T) {
	e := setup(t, prevEntry())
	if _, code := e.run("ENVIRONMENT=production"); code != 1 {
		t.Errorf("production: exit %d", code)
	}
	if _, code := e.run("IMAGE_REF_PORTAL=ghcr.io/o/r/portal:latest"); code != 1 {
		t.Errorf("tag ref: exit %d", code)
	}
	if n, _ := e.count("docker pull"); n != 0 {
		t.Errorf("docker pull ran %d times", n)
	}
}

func TestTokenNeverPrinted(t *testing.T) {
	e := setup(t, prevEntry())
	out, _ := e.run("FAKE_BAD="+digestB, "FAKE_HEALTH=nonet")
	log, _ := os.ReadFile(filepath.Join(e.dir, "calls.log"))
	if strings.Contains(out, "secret-xyz") || strings.Contains(string(log), "secret-xyz") {
		t.Error("GH_TOKEN leaked")
	}
}

func (e *env) writeHistory(content string) {
	e.t.Helper()
	write(e.t, filepath.Join(e.dir, "state/deploy/history.json"), content, 0o600)
}

func TestFailedRunIsRetriedOnSameSHA(t *testing.T) {
	e := setup(t, prevEntry())
	if _, code := e.run("FAKE_CC_FAIL=all"); code != 1 {
		t.Fatalf("first run exit %d", code)
	}
	if h := e.history(); h[0].Result != "failed" {
		t.Fatalf("entry: %+v", h[0])
	}
	before, _ := e.count("deploy-cc")
	out, code := e.run()
	if code != 0 {
		t.Fatalf("retry exit %d: %s", code, out)
	}
	if after, _ := e.count("deploy-cc"); after != before+1 {
		t.Errorf("retry did not redeploy the chaincode (%d -> %d)", before, after)
	}
}

func TestChaincodeOnlyChangeWithSmokeFailureRollsBackChaincode(t *testing.T) {
	e := setup(t, prevEntry())
	e.vars = append(e.vars, "IMAGE_REF_PORTAL="+digestA, "IMAGE_REF_ORACLE="+oracleA)
	if _, code := e.run("FAKE_BAD="+ccB, "FAKE_HEALTH=smoke-fail"); code != 1 {
		t.Fatalf("exit %d", code)
	}
	n, last := e.count("deploy-cc")
	h := e.history()[0]
	if n != 2 || !strings.HasSuffix(last, "CC_IMAGE_REF="+ccA) || strings.Join(h.RolledBack, ",") != "chaincode" || h.Result != "rolled-back" {
		t.Errorf("deploy-cc %d %q, entry %+v", n, last, h)
	}
}

func TestTamperedHistoryRefsAreNotRolledBackTo(t *testing.T) {
	e := setup(t, nil)
	e.writeHistory(`[{"SHA":"v1","Result":"deployed","Images":{"portal":"evil/x:latest","oracle":"` + oracleA + `","chaincode":"` + ccA + `"}}]`)
	out, code := e.run("FAKE_BAD="+digestB, "FAKE_HEALTH=nonet")
	if code != 1 || !strings.Contains(out, "nothing to roll back") {
		t.Fatalf("exit %d: %s", code, out)
	}
	if _, last := e.count("docker compose"); strings.Contains(last, "evil") {
		t.Errorf("rolled back to a tampered ref: %s", last)
	}
	if n, _ := e.count("docker pull evil"); n != 0 {
		t.Error("pulled tampered ref")
	}
}

func TestCorruptHistoryIsReplaced(t *testing.T) {
	e := setup(t, nil)
	e.writeHistory("{not json")
	if out, code := e.run(); code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if h := e.history(); len(h) != 1 || h[0].Result != "deployed" {
		t.Errorf("history: %+v", h)
	}
}

func TestRollbackThatStaysUnhealthyIsReported(t *testing.T) {
	e := setup(t, prevEntry())
	out, code := e.run("FAKE_BAD=ghcr.io", "FAKE_HEALTH=nonet")
	if code != 1 || !strings.Contains(out, "STILL UNHEALTHY") {
		t.Fatalf("exit %d: %s", code, out)
	}
}

func TestFailingChaincodeDeployLeavesAppsAlone(t *testing.T) {
	e := setup(t, prevEntry())
	if _, code := e.run("FAKE_CC_FAIL=all"); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if n, _ := e.count("docker compose"); n != 0 {
		t.Errorf("compose ran %d times after a failed chaincode deploy", n)
	}
	if h := e.history()[0]; h.Result != "failed" {
		t.Errorf("entry: %+v", h)
	}
}

func TestHistoryKeepsTwentyEntries(t *testing.T) {
	e := setup(t, nil)
	var parts []string
	for i := 0; i < 25; i++ {
		parts = append(parts, `{"SHA":"old","Result":"deployed","Images":{}}`)
	}
	e.writeHistory("[" + strings.Join(parts, ",") + "]")
	if out, code := e.run(); code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if h := e.history(); len(h) != 20 || h[0].SHA != "v2" {
		t.Errorf("len %d first %s", len(h), h[0].SHA)
	}
}

func TestUnchangedStackStillRunsComposeUp(t *testing.T) {
	e := setup(t, prevEntry())
	e.vars = append(e.vars, "IMAGE_REF_PORTAL="+digestA, "IMAGE_REF_ORACLE="+oracleA, "IMAGE_REF_CHAINCODE_SHOWCASE="+ccA)
	if out, code := e.run(); code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if n, _ := e.count("deploy-cc"); n != 0 {
		t.Errorf("deploy-cc ran")
	}
	if n, _ := e.count("docker compose"); n != 1 {
		t.Errorf("compose calls = %d, want 1", n)
	}
}

func TestMissingSettingIsNamed(t *testing.T) {
	e := setup(t, nil)
	write(t, filepath.Join(e.dir, "showcase.env"), "NETWORK_DIR=/x\n", 0o600)
	out, code := e.run()
	if code != 1 || !strings.Contains(out, "STATE_DIR missing") {
		t.Errorf("exit %d: %s", code, out)
	}
}
