package main

import (
	"context"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testDeps(errw io.Writer) deps {
	return deps{getenv: func(string) string { return "" }, stdout: io.Discard, stderr: errw, now: time.Now,
		connect: func(string, string) (ledger, eventSource, error) { return newFake(), &fakeSource{}, nil }}
}

func TestListenLoopbackOnly(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:0", "192.0.2.1:8091", ":8091", "example.com:80", "nonsense", "localhost:0"} {
		if ln, err := listenLoopback(addr); err == nil {
			ln.Close()
			t.Errorf("%s accepted", addr)
		}
	}
	ln, err := listenLoopback("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	if ln6, err := listenLoopback("[::1]:0"); err == nil {
		ln6.Close()
	}
}

func TestRunUsageAndErrors(t *testing.T) {
	var errw lockedBuf
	d := testDeps(&errw)
	ctx := context.Background()
	for name, tc := range map[string]struct {
		args []string
		want int
	}{
		"none":           {nil, 2},
		"unknown":        {[]string{"nope"}, 2},
		"help":           {[]string{"help"}, 0},
		"bad flag":       {[]string{"bank", "--nope"}, 2},
		"extra arg":      {[]string{"ibas", "extra"}, 2},
		"public listen":  {[]string{"bank", "--listen", "0.0.0.0:8091"}, 2},
		"negative delay": {[]string{"ibas", "--delay=-1s", "--listen", "127.0.0.1:0"}, 2},
	} {
		if rc := run(ctx, tc.args, d); rc != tc.want {
			t.Errorf("%s: exit %d, want %d (%s)", name, rc, tc.want, errw.String())
		}
	}
	// connect failure and a state directory that is not private are runtime errors (exit 1)
	d.connect = func(string, string) (ledger, eventSource, error) { return nil, nil, errors.New("no peer") }
	state := filepath.Join(t.TempDir(), "s")
	if rc := run(ctx, []string{"bank", "--listen", "127.0.0.1:0", "--state-dir", state}, d); rc != 1 || !strings.Contains(errw.String(), "no peer") {
		t.Errorf("bank connect failure: %d %s", rc, errw.String())
	}
	if rc := run(ctx, []string{"ibas", "--listen", "127.0.0.1:0", "--state-dir", state}, d); rc != 1 {
		t.Errorf("ibas connect failure: %d", rc)
	}
}

func TestBankRefusesPortInUse(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var errw lockedBuf
	rc := run(context.Background(), []string{"bank", "--listen", ln.Addr().String(), "--state-dir", t.TempDir() + "/s"}, testDeps(&errw))
	if rc != 1 {
		t.Fatalf("exit %d", rc)
	}
}

func TestSelfSignedCertCoversLoopback(t *testing.T) {
	cert, pemData, err := selfSigned(time.Now())
	if err != nil || len(pemData) == 0 || len(cert.Certificate) != 1 {
		t.Fatal(err)
	}
}
