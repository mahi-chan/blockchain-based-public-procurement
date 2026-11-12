package cdtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// showcase runs scripts/showcase.sh against stubs in a temp home; the real ~/.procurechain-showcase is never touched.
type showcase struct {
	t           *testing.T
	dir, home   string
	withCFlared bool
}

func newShowcase(t *testing.T, cloudflared string) *showcase {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not installed")
	}
	d := t.TempDir()
	bin := filepath.Join(d, "bin")
	for _, tool := range []string{"jq", "openssl", "curl", "peer"} {
		write(t, filepath.Join(bin, tool), "#!/bin/bash\nexit 0\n", 0o755)
	}
	// docker: records calls; "info" fails so `start` stops right after it has created its state directory.
	write(t, filepath.Join(bin, "docker"), "#!/bin/bash\necho \"docker $*\" >>\"$FAKE_DIR/calls.log\"\n[ \"$1\" = info ] && exit 1\nexit 0\n", 0o755)
	write(t, filepath.Join(d, "net/network.sh"), "#!/bin/bash\necho \"network.sh $*\" >>\"$FAKE_DIR/calls.log\"\n", 0o755)
	if cloudflared != "" {
		write(t, filepath.Join(bin, "cloudflared"), cloudflared, 0o755)
	}
	return &showcase{t: t, dir: d, home: filepath.Join(d, "home")}
}

func (s *showcase) run(stdin string, args ...string) (string, int) {
	s.t.Helper()
	root, _ := filepath.Abs("../..")
	cmd := exec.Command("bash", append([]string{filepath.Join(root, "scripts/showcase.sh")}, args...)...)
	cmd.Env = []string{"PATH=" + filepath.Join(s.dir, "bin") + ":" + os.Getenv("PATH"), "HOME=" + s.dir, "FAKE_DIR=" + s.dir,
		"PCBD_SHOWCASE_HOME=" + s.home, "PCBD_NETWORK_DIR=" + filepath.Join(s.dir, "net"), "TUNNEL_WAIT_S=5",
		"CLOUDFLARED=" + map[bool]string{true: "cloudflared", false: "cloudflared-not-installed"}[s.withCFlared]}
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
	s := newShowcase(t, "#!/bin/bash\necho 'INF Requesting new quick Tunnel' >&2\necho 'INF |  https://calm-otter-42.trycloudflare.com  |' >&2\nexec sleep 30\n")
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
	time.Sleep(50 * time.Millisecond)
	if out2, code := s.run("", "link"); code != 0 || !strings.HasPrefix(out2, "https://calm-otter-42.trycloudflare.com\n") {
		t.Fatalf("second link: code %d: %s", code, out2)
	}
}
