//go:build integration

package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"pcbd/internal/fabric"
)

// connect opens a gateway session as user ("org/name") with explicit timeouts.
func connect(t *testing.T, root, user string, endorse, submit, commit time.Duration) *fabric.Session {
	t.Helper()
	cfg, err := fabric.ConfigFromEnv(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	cfg.NetworkDir = filepath.Join(root, "network")
	cfg.User = user
	cfg.EndorseTimeout, cfg.SubmitTimeout, cfg.CommitTimeout = endorse, submit, commit
	s, err := fabric.ConnectConfig(cfg)
	if err != nil {
		t.Fatalf("connect as %s: %v", user, err)
	}
	t.Cleanup(s.Close)
	return s
}

// publish submits PublishTender for a fresh tender: a cheap write that needs the full endorsement path
// (PE and BPPA key-level policy plus the chaincode policy) and the ordering service. The closing time is an
// hour away, far beyond the demo time scale's minimum tender period.
func publish(s *fabric.Session, id string) error {
	h := sha256.Sum256([]byte(id))
	hx := hex.EncodeToString(h[:])
	closing := time.Now().Unix() + 3600
	_, err := s.Submit("PublishTender", id, "e2e "+id, "RFQ", hx, hx, "0", "1",
		strconv.FormatInt(closing, 10), strconv.FormatInt(closing+10, 10))
	return err
}

// exists reports whether the tender is on the ledger (read from a peer).
func exists(s *fabric.Session, id string) bool {
	out, err := s.Evaluate("GetTender", id)
	return err == nil && strings.Contains(string(out), `"`+id+`"`)
}

// docker runs a docker command with a timeout.
func docker(t *testing.T, timeout time.Duration, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput() // #nosec G204 -- fixed binary, test-controlled arguments
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, tail(string(out), 10))
	}
}

func ordererContainer(org string) string { return "orderer.ord-" + org + ".pcbd.bd" }

type ordererState struct {
	relation, status string
	height           int
	up               bool
}

// ordererStates asks every orderer's admin endpoint (osnadmin, mutual TLS) for the channel state, using
// network/env.sh's osnList. An unreachable orderer is reported with up=false.
func ordererStates(t *testing.T, root string, orgs []string) map[string]ordererState {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	script := `. network/env.sh
for k in "$@"; do
  if body=$(osnList "$k" 2>/dev/null); then
    echo "$k $(printf '%s' "$body" | jq -r '[.consensusRelation, .status, .height] | @tsv')"
  else
    echo "$k down"
  fi
done`
	cmd := exec.CommandContext(ctx, "bash", append([]string{"-c", script, "osn"}, orgs...)...) // #nosec G204 -- fixed script, org keys from the test
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("osnadmin query failed: %v\n%s", err, stderr.String())
	}
	res := map[string]ordererState{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[1] == "down" {
			res[f[0]] = ordererState{}
			continue
		}
		if len(f) != 4 {
			t.Fatalf("unexpected osnadmin summary line %q", line)
		}
		h, err := strconv.Atoi(f[3])
		if err != nil {
			t.Fatalf("bad height in %q", line)
		}
		res[f[0]] = ordererState{relation: f[1], status: f[2], height: h, up: true}
	}
	return res
}

// waitFor polls cond every few seconds until it returns "" (done) or the deadline passes (fatal with the
// last reason). Every wait in the fault test goes through here so nothing can hang the suite.
func waitFor(t *testing.T, what string, limit time.Duration, cond func() string) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for {
		reason := cond()
		if reason == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: not reached within %s (%s)", what, limit, reason)
		}
		time.Sleep(3 * time.Second)
	}
}

// submitEventually retries publish with a fresh tender ID per attempt (an attempt that timed out may still
// have committed) until one commits or the limit passes.
func submitEventually(t *testing.T, s *fabric.Session, prefix string, limit time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(limit)
	var last error
	for i := 1; time.Now().Before(deadline); i++ {
		id := fmt.Sprintf("%s-%d", prefix, i)
		if last = publish(s, id); last == nil {
			return id
		}
		t.Logf("attempt %d (%s) failed: %v", i, id, last)
		time.Sleep(3 * time.Second)
	}
	t.Fatalf("no transaction committed within %s, last error: %v", limit, last)
	return ""
}

var allOrderers = []string{"bppa", "bcc", "cag", "acc", "civil", "bb", "finance"}

// faultTolerance checks the SmartBFT claim of the report: 7 orderers (f = 2, quorum 5) keep ordering with
// 2 stopped, stop ordering with 3 stopped, and the stopped ones catch up after a restart.
// Orderers bb and finance go down first, then civil: none of them is the first orderer in the consenter
// list (the initial SmartBFT leader), and the client talks to the LGED peer's gateway, not to an orderer.
func faultTolerance(t *testing.T, root string) {
	// restart whatever this test stopped, also when it fails half way (docker start on a running container is a no-op)
	t.Cleanup(func() {
		for _, k := range []string{"bb", "finance", "civil"} {
			_ = exec.Command("docker", "start", ordererContainer(k)).Run() // #nosec G204 -- fixed command
		}
	})
	start := time.Now()
	s := connect(t, root, "lged/pe1", 30*time.Second, 60*time.Second, 120*time.Second)

	st := ordererStates(t, root, allOrderers)
	for _, k := range allOrderers {
		if !st[k].up || st[k].relation != "consenter" {
			t.Fatalf("precondition: orderer %s is not an active consenter: %+v", k, st[k])
		}
	}

	t.Log("fault: stopping 2 of 7 orderers (bb, finance); ordering must continue")
	docker(t, 2*time.Minute, "stop", ordererContainer("bb"), ordererContainer("finance"))
	t0 := time.Now()
	id := submitEventually(t, s, "FT-2DOWN", 3*time.Minute)
	if !exists(s, id) {
		t.Fatalf("tender %s reported committed but cannot be read back", id)
	}
	t.Logf("fault: 2 down, %s committed in %s", id, time.Since(t0).Round(time.Millisecond))

	t.Log("fault: stopping a 3rd orderer (civil); only 4 of 7 are left, below the quorum of 5")
	docker(t, 2*time.Minute, "stop", ordererContainer("civil"))
	short := connect(t, root, "lged/pe1", 30*time.Second, 30*time.Second, 25*time.Second)
	const blockedID = "FT-3DOWN"
	t1 := time.Now()
	err := publish(short, blockedID)
	elapsed := time.Since(t1)
	if err == nil {
		t.Fatalf("a transaction committed with 3 of 7 orderers down (quorum is 5)")
	}
	if elapsed > 2*time.Minute {
		t.Fatalf("the blocked submit took %s to fail, the bound is 2m", elapsed)
	}
	if exists(s, blockedID) {
		t.Fatalf("tender %s is on the ledger although ordering has no quorum", blockedID)
	}
	t.Logf("fault: 3 down, submit failed after %s as required: %v", elapsed.Round(time.Millisecond), err)

	t.Log("fault: restarting bb, finance and civil")
	docker(t, 2*time.Minute, "start", ordererContainer("bb"), ordererContainer("finance"), ordererContainer("civil"))
	waitFor(t, "restarted orderers reachable as consenters", 3*time.Minute, func() string {
		st := ordererStates(t, root, allOrderers)
		for _, k := range allOrderers {
			if !st[k].up || st[k].relation != "consenter" {
				return fmt.Sprintf("%s: %+v", k, st[k])
			}
		}
		return ""
	})
	t2 := time.Now()
	id = submitEventually(t, s, "FT-RECOVERED", 4*time.Minute)
	if !exists(s, id) {
		t.Fatalf("tender %s reported committed but cannot be read back", id)
	}
	t.Logf("fault: all 7 back, %s committed after %s", id, time.Since(t2).Round(time.Millisecond))

	waitFor(t, "all 7 orderers at the same block height", 4*time.Minute, func() string {
		st := ordererStates(t, root, allOrderers)
		ref := st["bppa"].height
		for _, k := range allOrderers {
			if !st[k].up || st[k].height != ref {
				return fmt.Sprintf("heights: %v", func() map[string]int {
					m := map[string]int{}
					for k, v := range st {
						m[k] = v.height
					}
					return m
				}())
			}
		}
		return ""
	})
	final := ordererStates(t, root, allOrderers)
	t.Logf("fault: all orderers at height %d, fault test took %s", final["bppa"].height, time.Since(start).Round(time.Second))
}
