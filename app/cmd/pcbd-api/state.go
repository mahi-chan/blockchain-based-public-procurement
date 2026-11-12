package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

// stateDir is the 0700 directory that holds every piece of custodial state (account hashes, sessions, salts, shares).
type stateDir struct {
	root string
	fs   *os.Root // every file access goes through it, so no path can leave the directory
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// validID reports whether s may be used as one path element of the state directory (tender, bidder and complaint IDs).
func validID(s string) bool { return idPattern.MatchString(s) && !strings.Contains(s, "..") }

// defaultStateDir is $PCBD_STATE_DIR, else $HOME/.procurechain-showcase/state.
func defaultStateDir(getenv func(string) string) string {
	if d := getenv("PCBD_STATE_DIR"); d != "" {
		return d
	}
	return filepath.Join(getenv("HOME"), ".procurechain-showcase", "state")
}

// openState requires root to exist, be a directory owned by the current user, and have mode exactly 0700.
func openState(root string) (*stateDir, error) {
	fi, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("state dir: %w", err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("state dir %s is not a directory", root)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return nil, fmt.Errorf("state dir %s is not owned by the current user", root)
	}
	if fi.Mode().Perm() != 0o700 {
		return nil, fmt.Errorf("state dir %s has mode %04o: run chmod 700 %s", root, fi.Mode().Perm(), root)
	}
	fs, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("state dir: %w", err)
	}
	return &stateDir{root: root, fs: fs}, nil
}

// relPath validates every element and joins them relative to the state root; nothing is touched on failure.
func (s *stateDir) relPath(parts ...string) (string, error) {
	for _, p := range parts {
		if !validID(p) {
			return "", fmt.Errorf("invalid identifier %q", p)
		}
	}
	return filepath.Join(parts...), nil
}

// path is relPath below the state root, as an absolute path for callers that need one (never for reads or writes here).
func (s *stateDir) path(parts ...string) (string, error) {
	rp, err := s.relPath(parts...)
	if err != nil {
		return "", err
	}
	return filepath.Join(s.root, rp), nil
}

func (s *stateDir) readFile(parts ...string) ([]byte, error) {
	rp, err := s.relPath(parts...)
	if err != nil {
		return nil, err
	}
	return s.fs.ReadFile(rp)
}

func (s *stateDir) exists(parts ...string) bool {
	rp, err := s.relPath(parts...)
	if err != nil {
		return false
	}
	_, err = s.fs.Stat(rp)
	return err == nil
}

func (s *stateDir) remove(parts ...string) error {
	rp, err := s.relPath(parts...)
	if err != nil {
		return err
	}
	return s.fs.Remove(rp)
}

// writeJSON stores v at rel ("a/b.json", each element validated) atomically with mode 0600; parents get 0700.
func (s *stateDir) writeJSON(rel string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.writeFile(rel, b)
}

// writeFile is writeJSON for raw bytes (for example a complaint's grounds text).
func (s *stateDir) writeFile(rel string, b []byte) error {
	p, err := s.relPath(strings.Split(rel, "/")...)
	if err != nil {
		return err
	}
	if err := s.fs.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmpName := filepath.Join(filepath.Dir(p), ".tmp-"+rand.Text())
	tmp, err := s.fs.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = tmp.Write(b)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = s.fs.Rename(tmpName, p)
	}
	if err != nil {
		_ = s.fs.Remove(tmpName)
	}
	return err
}

// readJSON loads rel into v; a missing file returns an error satisfying errors.Is(err, os.ErrNotExist).
func (s *stateDir) readJSON(rel string, v any) error {
	b, err := s.readFile(strings.Split(rel, "/")...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", rel, errors.Join(errors.New("corrupt state file"), err))
	}
	return nil
}
