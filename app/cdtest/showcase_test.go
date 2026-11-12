package cdtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// showcase runs scripts/showcase.sh against stubs in a temp home; the real ~/.procurechain-showcase is never touched.
type showcase struct {
	t           *testing.T
	dir, home   string
	withCFlared bool
	extra       []string
}

func newShowcase(t *testing.T, cloudflared string) *showcase {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not installed")
	}
	d := t.TempDir()
	bin := filepath.Join(d, "bin")
	for _, tool := range []string{"jq", "openssl", "curl", "peer", "go"} {
		write(t, filepath.Join(bin, tool), "#!/bin/bash\nexit 0\n", 0o755)
	}
	// docker: records calls; FAKE_NO_DOCKER=1 makes "info" fail; "ps" lists a container while the fake network is up.
	write(t, filepath.Join(bin, "docker"), `#!/bin/bash
echo "docker $*" >>"$FAKE_DIR/calls.log"
if [ "$1" = info ] && [ -n "${FAKE_NO_DOCKER:-}" ]; then exit 1; fi
if [ "$1" = ps ] && [ -f "$FAKE_DIR/containers" ]; then echo abc123; fi
exit 0
`, 0o755)
	write(t, filepath.Join(d, "net/network.sh"), `#!/bin/bash
echo "network.sh $*" >>"$FAKE_DIR/calls.log"
case "$1" in
up) touch "$FAKE_DIR/containers" ;;
down) rm -f "$FAKE_DIR/containers" ;;
esac
[ "$1" = "${FAKE_FAIL:-}" ] && exit 1
exit 0
`, 0o755)
	// pcbd CLI: records calls; B001 "already registered" when FAKE_ALREADY is set; FAKE_REG_FAIL=<id> fails that id.
	write(t, filepath.Join(d, "pcbd"), `#!/bin/bash
echo "pcbd $*" >>"$FAKE_DIR/calls.log"
if [ "$4" = RegisterBidder ] && [ "$5" = "${FAKE_REG_FAIL:-}" ]; then echo boom >&2; exit 1; fi
if [ "$4" = RegisterBidder ] && [ "$5" = B001 ] && [ -n "${FAKE_ALREADY:-}" ]; then echo "bidder B001 already registered" >&2; exit 1; fi
exit 0
`, 0o755)
	for n := 1; n <= 5; n++ {
		write(t, filepath.Join(d, "net/organizations/peerOrganizations/bppa.pcbd.bd/users/bidder"+strconv.Itoa(n)+"@bppa.pcbd.bd/msp/signcerts/c.pem"), "x", 0o644)
	}
	if cloudflared != "" {
		write(t, filepath.Join(bin, "cloudflared"), cloudflared, 0o755)
	}
	sc := &showcase{t: t, dir: d, home: filepath.Join(d, "home")}
	t.Cleanup(func() { // stop any stub tunnel a test left running
		if b, err := os.ReadFile(filepath.Join(sc.home, "state", "tunnel.pid")); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 1 {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	return sc
}

func (s *showcase) run(stdin string, args ...string) (string, int) {
	s.t.Helper()
	root, _ := filepath.Abs("../..")
	cmd := exec.Command("bash", append([]string{filepath.Join(root, "scripts/showcase.sh")}, args...)...)
	cmd.Env = []string{"PATH=" + filepath.Join(s.dir, "bin") + ":" + os.Getenv("PATH"), "HOME=" + s.dir, "FAKE_DIR=" + s.dir,
		"PCBD_SHOWCASE_HOME=" + s.home, "PCBD_BIN=" + filepath.Join(s.dir, "pcbd"), "PCBD_NETWORK_DIR=" + filepath.Join(s.dir, "net"), "TUNNEL_WAIT_S=5",
		"CLOUDFLARED=" + map[bool]string{true: "cloudflared", false: "cloudflared-not-installed"}[s.withCFlared]}
	cmd.Env = append(cmd.Env, s.extra...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		s.t.Fatal(err)
	}
	return string(out), code
}

func (s *showcase) calls() string {
	b, _ := os.ReadFile(filepath.Join(s.dir, "calls.log"))
	return string(b)
}

func TestShowcaseSelftest(t *testing.T) {
	s := newShowcase(t, "")
	if out, code := s.run("", "selftest"); code != 0 || !strings.Contains(out, "selftest: ok") {
		t.Fatalf("code %d: %s", code, out)
	}
}

func TestShowcaseUsage(t *testing.T) {
	s := newShowcase(t, "")
	out, code := s.run("")
	if code != 2 {
		t.Fatalf("code %d", code)
	}
	for _, c := range []string{"start", "stop", "status", "link", "reset", "reset-passwords"} {
		if !strings.Contains(out, c) {
			t.Errorf("usage lacks %q: %s", c, out)
		}
	}
}

func TestShowcaseStartRefusesWithoutCloudflared(t *testing.T) {
	s := newShowcase(t, "")
	out, code := s.run("", "start")
	if code == 0 || !strings.Contains(out, "cloudflared is not installed") || !strings.Contains(out, "never downloads") {
		t.Fatalf("code %d: %s", code, out)
	}
	if s.calls() != "" {
		t.Errorf("start touched docker before refusing: %s", s.calls())
	}
	if _, err := os.Stat(s.home); err == nil {
		t.Error("state directory created before the refusal")
	}
}

func TestShowcaseStartCreatesPrivateState(t *testing.T) {
	s := newShowcase(t, "#!/bin/bash\nexit 0\n")
	s.withCFlared = true
	s.extra = []string{"FAKE_NO_DOCKER=1"}
	if out, code := s.run("", "start"); code == 0 || !strings.Contains(out, "Docker daemon") {
		t.Fatalf("expected to stop at the docker check, code %d: %s", code, out)
	}
	for p, want := range map[string]os.FileMode{s.home: 0o700, filepath.Join(s.home, "state"): 0o700, filepath.Join(s.home, "showcase.env"): 0o600} {
		fi, err := os.Stat(p)
		if err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v, want %o (%v)", p, fi, want, err)
		}
	}
	b, _ := os.ReadFile(filepath.Join(s.home, "showcase.env"))
	if !strings.Contains(string(b), "STATE_DIR="+s.home+"/state\n") || !strings.Contains(string(b), "COMPOSE_FILE=") {
		t.Errorf("showcase.env: %s", b)
	}
}

func TestShowcaseResetNeedsTypedConfirmation(t *testing.T) {
	s := newShowcase(t, "")
	marker := filepath.Join(s.home, "state", "accounts.json")
	write(t, marker, "{}", 0o600)
	for _, in := range []string{"", "reset\n", "no\n"} {
		if out, code := s.run(in, "reset"); code == 0 || !strings.Contains(out, "not confirmed") {
			t.Fatalf("input %q: code %d: %s", in, code, out)
		}
		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("state wiped without confirmation (input %q)", in)
		}
	}
	if strings.Contains(s.calls(), "network.sh down") {
		t.Fatal("network.sh down ran without confirmation")
	}
	if out, code := s.run("RESET\n", "reset"); code != 0 {
		t.Fatalf("code %d: %s", code, out)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("typed RESET did not wipe the state")
	}
	if !strings.Contains(s.calls(), "network.sh down") {
		t.Error("network.sh down not called")
	}
}

func TestShowcaseResetYesSkipsPrompt(t *testing.T) {
	s := newShowcase(t, "")
	marker := filepath.Join(s.home, "state", "accounts.json")
	write(t, marker, "{}", 0o600)
	if out, code := s.run("", "reset", "--yes"); code != 0 {
		t.Fatalf("code %d: %s", code, out)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("--yes did not wipe the state")
	}
}

func TestShowcaseLinkParsesCloudflaredOutput(t *testing.T) {
	s := newShowcase(t, "#!/bin/bash\necho 'Post \"https://api.trycloudflare.com/tunnel\"' >&2\necho 'INF Requesting new quick Tunnel' >&2\necho 'INF |  https://calm-otter-42.trycloudflare.com  |' >&2\nsleep 30\n")
	s.withCFlared = true
	out, code := s.run("", "link")
	defer func() {
		if b, err := os.ReadFile(filepath.Join(s.home, "state", "tunnel.pid")); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	}()
	if code != 0 || !strings.HasPrefix(out, "https://calm-otter-42.trycloudflare.com\n") {
		t.Fatalf("code %d: %s", code, out)
	}
	fi, err := os.Stat(filepath.Join(s.home, "state", "tunnel.log"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("tunnel.log: %v %v", fi, err)
	}
	// a second call reuses the running tunnel and prints the same URL
	if out2, code := s.run("", "link"); code != 0 || !strings.HasPrefix(out2, "https://calm-otter-42.trycloudflare.com\n") {
		t.Fatalf("second link: code %d: %s", code, out2)
	}
}

func (s *showcase) has(name string) bool {
	_, err := os.Stat(filepath.Join(s.home, name))
	return err == nil
}

func TestShowcaseStartResumesAfterHalfBuiltNetwork(t *testing.T) {
	s := newShowcase(t, urlStub)
	s.withCFlared = true
	s.extra = []string{"FAKE_FAIL=enroll"}
	if out, code := s.run("", "start"); code == 0 {
		t.Fatalf("expected failure: %s", out)
	}
	if s.has("network.built") {
		t.Fatal("marker written although enroll failed")
	}
	// containers exist now, but the network is not complete: the next start must rebuild, not just docker start
	s.extra = nil
	if out, code := s.run("", "start"); code != 0 {
		t.Fatalf("code %d: %s", code, out)
	}
	if n := strings.Count(s.calls(), "network.sh up"); n != 2 {
		t.Errorf("network.sh up ran %d times, want 2:\n%s", n, s.calls())
	}
	if !s.has("network.built") || !s.has(".registered") {
		t.Error("markers missing after a complete start")
	}
	// third start: built network is only restarted, including couchdb
	if out, code := s.run("", "start"); code != 0 {
		t.Fatalf("code %d: %s", code, out)
	}
	if n := strings.Count(s.calls(), "network.sh up"); n != 2 {
		t.Errorf("complete network was rebuilt: %d", n)
	}
	if !strings.Contains(s.calls(), "docker start abc123") || !strings.Contains(s.calls(), "name=couchdb.bppa") {
		t.Errorf("containers (incl. couchdb) not restarted:\n%s", s.calls())
	}
}

func TestShowcaseRegistrationIsResumable(t *testing.T) {
	s := newShowcase(t, urlStub)
	s.withCFlared = true
	s.extra = []string{"FAKE_REG_FAIL=B003"}
	if out, code := s.run("", "start"); code == 0 || !strings.Contains(out, "boom") {
		t.Fatalf("code %d: %s", code, out)
	}
	if s.has(".registered") {
		t.Fatal("registered marker written after a failure")
	}
	s.extra = []string{"FAKE_ALREADY=1"} // B001 is already on the ledger now: counts as done
	if out, code := s.run("", "start"); code != 0 {
		t.Fatalf("code %d: %s", code, out)
	}
	if !s.has(".registered") || strings.Count(s.calls(), "network.sh up") != 1 {
		t.Errorf("registered=%v\n%s", s.has(".registered"), s.calls())
	}
}

func TestShowcaseStopStopsEveryNetworkContainer(t *testing.T) {
	s := newShowcase(t, "")
	write(t, filepath.Join(s.dir, "containers"), "", 0o644)
	if out, code := s.run("", "stop"); code != 0 || !strings.Contains(out, "stopped") {
		t.Fatalf("code %d: %s", code, out)
	}
	for _, want := range []string{"compose -f", "name=couchdb.bppa", "docker stop abc123"} {
		if !strings.Contains(s.calls(), want) {
			t.Errorf("missing %q in:\n%s", want, s.calls())
		}
	}
}

func TestShowcaseStatus(t *testing.T) {
	s := newShowcase(t, "")
	out, code := s.run("", "status")
	if code != 0 || !strings.Contains(out, "orderers up: 0 of 7") || !strings.Contains(out, "tunnel: no tunnel") || !strings.Contains(out, "portal: not running") {
		t.Fatalf("code %d: %s", code, out)
	}
}

func TestShowcaseStaleTunnelPidIsIgnored(t *testing.T) {
	s := newShowcase(t, "#!/bin/bash\necho 'https://fresh-one-1.trycloudflare.com' >&2\nsleep 30\n")
	s.withCFlared = true
	write(t, filepath.Join(s.home, "state", "tunnel.pid"), "1", 0o600) // pid 1 is alive but not cloudflared
	out, code := s.run("", "link")
	if b, err := os.ReadFile(filepath.Join(s.home, "state", "tunnel.pid")); err == nil {
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid != 1 {
			defer func() { _ = syscall.Kill(pid, syscall.SIGKILL) }()
		}
	}
	if code != 0 || !strings.HasPrefix(out, "https://fresh-one-1.trycloudflare.com\n") {
		t.Fatalf("code %d: %s", code, out)
	}
}

const urlStub = "#!/bin/bash\necho 'https://x-y-1.trycloudflare.com' >&2\nsleep 30\n"
