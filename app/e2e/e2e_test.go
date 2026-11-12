//go:build integration

// Package e2e drives the real network scripts end to end: bring-up, deploy, smoke test and the demo, then on the
// same running network a BFT fault-tolerance check (fault_test.go) and a short load check (load_test.go).
// PCBD_E2E_REUSE=1 (development only) skips bring-up, smoke and demo and leaves the network running: it needs a
// network that is already up, enrolled and deployed (network.sh up, channel, enroll, deploy demo).
// Run: cd app && go test -tags integration -timeout 40m ./e2e/...
// It needs Docker, the Fabric 3.1.5 binaries (see network/README.md or .ci/integration-setup.sh), jq and openssl.
package e2e

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// repoRoot is the repository root (this package lives in app/e2e).
func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs(filepath.Join(wd, "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// run executes a script from the repo root with no stdin (no TTY), returns its combined output and keeps a
// copy under .ci/artifacts/ for failure analysis.
func run(t *testing.T, root string, timeout time.Duration, name string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(root, name), args...) // #nosec G204 -- fixed repo scripts, test-controlled arguments
	cmd.Dir = root
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	start := time.Now()
	err := cmd.Run()
	out := buf.String()
	label := strings.NewReplacer("/", "_", " ", "_").Replace(strings.TrimSpace(name + " " + strings.Join(args, " ")))
	dir := filepath.Join(root, ".ci", "artifacts")
	if mkErr := os.MkdirAll(dir, 0o750); mkErr == nil {
		_ = os.WriteFile(filepath.Join(dir, "e2e-"+label+".log"), []byte(out), 0o600)
	}
	t.Logf("%s %s: %s (err %v)", name, strings.Join(args, " "), time.Since(start).Round(time.Second), err)
	return out, err
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func TestLiveNetworkAndDemo(t *testing.T) {
	root := repoRoot(t)
	if err := exec.Command("docker", "info").Run(); err != nil { // #nosec G204 -- fixed command
		t.Skipf("docker is not reachable: %v", err)
	}
	network := "network/network.sh"
	// always leave the machine clean, also after a failed step or a timeout
	reuse := os.Getenv("PCBD_E2E_REUSE") == "1"
	t.Cleanup(func() {
		if reuse {
			return
		}
		if t.Failed() { // keep container logs for the CI artifact upload before the volumes disappear
			_, _ = run(t, root, 5*time.Minute, ".ci/collect-logs.sh")
		}
		if out, err := run(t, root, 10*time.Minute, network, "down"); err != nil {
			t.Errorf("network.sh down failed: %v\n%s", err, tail(out, 20))
		}
	})

	step := func(timeout time.Duration, name string, args ...string) string {
		t.Helper()
		out, err := run(t, root, timeout, name, args...)
		if err != nil {
			t.Fatalf("%s %s failed: %v\n--- last output ---\n%s", name, strings.Join(args, " "), err, tail(out, 60))
		}
		return out
	}

	if reuse {
		scenarios(t, root)
		portalJourney(t, root)
		faultTolerance(t, root)
		loadCheck(t, root)
		return
	}
	step(10*time.Minute, network, "down") // start from a clean slate
	step(15*time.Minute, network, "up")
	step(10*time.Minute, network, "channel")
	step(10*time.Minute, network, "enroll")
	step(15*time.Minute, network, "deploy", "demo")

	out := step(10*time.Minute, network, "smoke")
	// the number of checks changes with the chaincode API; the contract is "no FAIL and the success line"
	if regexp.MustCompile(`(?m)^FAIL `).MatchString(out) || !regexp.MustCompile(`(?m)^PASS `).MatchString(out) {
		t.Fatalf("smoke: want at least one PASS line and no FAIL\n%s", tail(out, 30))
	}
	if !strings.Contains(out, "smoke: all checks passed") {
		t.Fatalf("smoke: success line missing\n%s", tail(out, 10))
	}

	// demo.sh starts with network down and rebuilds the network itself
	out = step(30*time.Minute, "scripts/demo.sh")
	for _, want := range []string{"DEMO COMPLETE", "ok: DEMO-A status = CONTRACTED", "ok: DEMO-A winner = B003", "ok: DEMO-B status = CLOSED"} {
		if !strings.Contains(out, want) {
			t.Errorf("demo output lacks %q", want)
		}
	}
	if strings.Contains(out, "DEMO FAILED") {
		t.Errorf("demo printed DEMO FAILED")
	}

	if t.Failed() {
		return // do not pile fault injection on a network that already misbehaves
	}
	// the network stays up after the demo: reuse it
	scenarios(t, root)
	portalJourney(t, root)
	faultTolerance(t, root)
	loadCheck(t, root)
}
