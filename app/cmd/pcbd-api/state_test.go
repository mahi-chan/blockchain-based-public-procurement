package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newState(t *testing.T) *stateDir {
	t.Helper()
	d := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := openState(d)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestOpenStateRequires0700(t *testing.T) {
	d := filepath.Join(t.TempDir(), "s")
	if _, err := openState(d); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing dir: %v", err)
	}
	if err := os.Mkdir(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := openState(d); err == nil || !strings.Contains(err.Error(), "chmod 700") {
		t.Fatalf("0755: %v", err)
	}
	f := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openState(f); err == nil {
		t.Fatal("a file is not a state dir")
	}
}

func TestStatePathRejectsTraversal(t *testing.T) {
	st := newState(t)
	for _, bad := range []string{"..", "../x", "a/b", "", "x\x00", strings.Repeat("a", 65), ".hidden", "a..b"} {
		if _, err := st.path("tenders", bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if p, err := st.path("tenders", "T-2026.1"); err != nil || !strings.HasPrefix(p, st.root) {
		t.Fatal(p, err)
	}
}

func TestWriteJSONIs0600AndAtomic(t *testing.T) {
	st := newState(t)
	if err := st.writeJSON("tenders/T1/salt.json", map[string]string{"a": "b"}); err != nil {
		t.Fatal(err)
	}
	p, _ := st.path("tenders", "T1", "salt.json")
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal(fi, err)
	}
	if fi, _ := os.Stat(filepath.Dir(p)); fi.Mode().Perm() != 0o700 {
		t.Fatal("parent dir mode", fi.Mode())
	}
	if m, _ := filepath.Glob(filepath.Join(filepath.Dir(p), "*tmp*")); len(m) != 0 {
		t.Fatal("temp file left", m)
	}
	var got map[string]string
	if err := st.readJSON("tenders/T1/salt.json", &got); err != nil || got["a"] != "b" {
		t.Fatal(got, err)
	}
	if err := st.readJSON("tenders/T1/none.json", &got); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := st.writeJSON("../evil.json", 1); err == nil {
		t.Fatal("traversal accepted")
	}
	if err := os.WriteFile(p, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.readJSON("tenders/T1/salt.json", &got); err == nil {
		t.Fatal("corrupt file accepted")
	}
}

func TestDefaultStateDir(t *testing.T) {
	if d := defaultStateDir(func(k string) string { return map[string]string{"PCBD_STATE_DIR": "/x"}[k] }); d != "/x" {
		t.Fatal(d)
	}
	if d := defaultStateDir(func(k string) string { return map[string]string{"HOME": "/h"}[k] }); d != "/h/.procurechain-showcase/state" {
		t.Fatal(d)
	}
}
