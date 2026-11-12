package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"golang.org/x/crypto/argon2"
)

const (
	argonPrefix  = "$argon2id$v=19$m=65536,t=3,p=2$"
	passwordLen  = 20
	accountLimit = 5                // consecutive failures that lock an account
	clientLimit  = 20               // failures from one client address within lockWindow that lock the address
	lockWindow   = 15 * time.Minute // also the lock duration
	maxClients   = 10000
)

// hashPassword returns a PHC-encoded argon2id hash (m=65536 KiB, t=3, p=2, 16-byte salt).
func hashPassword(pw string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	h := argon2.IDKey([]byte(pw), salt, 3, 64*1024, 2, 32)
	return argonPrefix + base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(h), nil
}

// verifyPassword compares in constant time; anything that is not exactly our parameter set is false.
func verifyPassword(encoded, pw string) bool {
	rest, ok := strings.CutPrefix(encoded, argonPrefix)
	if !ok {
		return false
	}
	s, h, ok := strings.Cut(rest, "$")
	if !ok {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(s)
	want, err2 := base64.RawStdEncoding.DecodeString(h)
	if err1 != nil || err2 != nil || len(salt) != 16 || len(want) != 32 {
		return false
	}
	return subtle.ConstantTimeCompare(argon2.IDKey([]byte(pw), salt, 3, 64*1024, 2, 32), want) == 1
}

const pwAlphabet = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789" // no 0 O 1 l I

// newPassword returns passwordLen random characters from pwAlphabet.
func newPassword() (string, error) {
	b := make([]byte, passwordLen)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(pwAlphabet))))
		if err != nil {
			return "", err
		}
		b[i] = pwAlphabet[n.Int64()]
	}
	return string(b), nil
}

type account struct {
	Username, Identity, Hash string
	Failed                   int
	LockedUntil              int64
}

type credential struct{ Username, Identity, Title, Password string }

var errBadLogin = errors.New("username or password is incorrect")

// lockedError means login is refused for now. Client is true when the client address (not the account) is locked;
// only that case may be shown to the user, so locked accounts cannot be told apart from unknown ones.
type lockedError struct {
	Until  time.Time
	Client bool
}

func (e *lockedError) Error() string {
	return "too many attempts, locked until " + e.Until.Format(time.RFC3339)
}

const accountsFile = "accounts.json"

type accountStore struct {
	st  *stateDir
	now func() time.Time

	mu      sync.Mutex
	fails   map[string][]int64 // client -> failure times within lockWindow
	blocked map[string]int64   // client -> locked until
	dummy   string
	once    sync.Once
}

func newAccountStore(st *stateDir, now func() time.Time) *accountStore {
	return &accountStore{st: st, now: now, fails: map[string][]int64{}, blocked: map[string]int64{}}
}

func (s *accountStore) load() (map[string]account, error) {
	m := map[string]account{}
	if err := s.st.readJSON(accountsFile, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// initAccounts creates one account with a fresh random password per login identity of the roster.
func (s *accountStore) initAccounts(reset bool) ([]credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.st.path(accountsFile)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(p); err == nil && !reset {
		return nil, errors.New("accounts.json already exists; use 'accounts reset-passwords' to issue new passwords")
	}
	m, creds := map[string]account{}, []credential{}
	for _, e := range roster {
		if !e.Login {
			continue
		}
		pw, err := newPassword()
		if err != nil {
			return nil, err
		}
		h, err := hashPassword(pw)
		if err != nil {
			return nil, err
		}
		u := username(e.Identity)
		m[u] = account{Username: u, Identity: e.Identity, Hash: h}
		creds = append(creds, credential{u, e.Identity, e.Title, pw})
	}
	return creds, s.st.writeJSON(accountsFile, m)
}

// authenticate checks a login. Unknown users still pay for a hash verification and count only against the client.
func (s *accountStore) authenticate(user, password, client string) (account, error) {
	s.once.Do(func() { s.dummy, _ = hashPassword("dummy") })
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if until := s.blocked[client]; until > now.Unix() {
		return account{}, &lockedError{Until: time.Unix(until, 0), Client: true}
	}
	m, err := s.load()
	if err != nil {
		return account{}, err
	}
	a, known := m[user]
	if !known {
		verifyPassword(s.dummy, password)
		s.clientFailed(client, now)
		return account{}, errBadLogin
	}
	if a.LockedUntil != 0 && a.LockedUntil <= now.Unix() {
		a.Failed, a.LockedUntil = 0, 0
	}
	ok := verifyPassword(a.Hash, password)
	switch {
	case a.LockedUntil > now.Unix():
		s.clientFailed(client, now)
		return account{}, &lockedError{Until: time.Unix(a.LockedUntil, 0)}
	case ok:
		a.Failed = 0
	default:
		a.Failed++
		if a.Failed >= accountLimit {
			a.LockedUntil = now.Add(lockWindow).Unix()
		}
		s.clientFailed(client, now)
	}
	m[user] = a
	if err := s.st.writeJSON(accountsFile, m); err != nil {
		return account{}, err
	}
	if !ok {
		return account{}, errBadLogin
	}
	return a, nil
}

// stamp fingerprints the account's current password hash ("" for an unknown account or unreadable store).
func (s *accountStore) stamp(user string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.load()
	if err != nil || m[user].Hash == "" {
		return ""
	}
	h := sha256.Sum256([]byte(m[user].Hash))
	return hex.EncodeToString(h[:8])
}

func (s *accountStore) clientFailed(client string, now time.Time) {
	if len(s.fails) > maxClients { // backstop against a spray of spoofed addresses
		s.fails, s.blocked = map[string][]int64{}, map[string]int64{}
	}
	cut := now.Add(-lockWindow).Unix()
	keep := s.fails[client][:0]
	for _, t := range s.fails[client] {
		if t > cut {
			keep = append(keep, t)
		}
	}
	keep = append(keep, now.Unix())
	s.fails[client] = keep
	if len(keep) >= clientLimit {
		s.blocked[client] = now.Add(lockWindow).Unix()
	}
}

var stdout io.Writer = os.Stdout // swapped in tests

// accountsCmd implements "pcbd-api accounts init|reset-passwords [--state DIR] [--sheet FILE]".
func accountsCmd(args []string) error {
	if len(args) == 0 || (args[0] != "init" && args[0] != "reset-passwords") {
		return errors.New("usage: pcbd-api accounts init|reset-passwords [--state DIR] [--sheet FILE]")
	}
	reset := args[0] == "reset-passwords"
	fs := flag.NewFlagSet("accounts", flag.ContinueOnError)
	dir := fs.String("state", defaultStateDir(os.Getenv), "state directory")
	sheet := fs.String("sheet", "", "account sheet file (default <state>/../account-sheet.txt)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		return err
	}
	st, err := openState(*dir)
	if err != nil {
		return err
	}
	creds, err := newAccountStore(st, time.Now).initAccounts(reset)
	if err != nil {
		return err
	}
	if reset { // old sessions belong to the old passwords
		if p, err := st.path("sessions.json"); err == nil {
			_ = os.Remove(p)
		}
	}
	if *sheet == "" {
		*sheet = filepath.Join(filepath.Dir(filepath.Clean(*dir)), "account-sheet.txt")
	}
	if err := writeSheet(*sheet, creds); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(stdout, "account sheet:", *sheet)
	return nil
}

func writeSheet(path string, creds []credential) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) // #nosec G304 -- operator-chosen output path
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	w := tabwriter.NewWriter(f, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "Organisation\tRole\tUsername\tPassword")
	for _, c := range creds {
		e, _ := rosterByIdentity(c.Identity)
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", e.Org, c.Title, c.Username, c.Password)
	}
	_, _ = fmt.Fprintln(w, "\nHand this sheet over in person or by a private channel; it is never stored elsewhere.")
	return w.Flush()
}
