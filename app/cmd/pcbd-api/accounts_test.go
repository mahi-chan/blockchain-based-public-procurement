package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHashVerifyRoundTrip(t *testing.T) {
	h, err := hashPassword("pw")
	if err != nil || !strings.HasPrefix(h, "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Fatal(h, err)
	}
	if !verifyPassword(h, "pw") || verifyPassword(h, "pw2") {
		t.Fatal("verify")
	}
}

func TestVerifyRejectsMalformed(t *testing.T) {
	for _, bad := range []string{"", "$argon2id$", "$2a$10$abcdefghijklmnopqrstuv", argonPrefix, argonPrefix + "!!$!!", argonPrefix + "AAAA$AAAA", "$argon2id$v=19$m=1,t=1,p=1$AAAA$AAAA"} {
		if verifyPassword(bad, "x") {
			t.Errorf("%q verified", bad)
		}
	}
}

func TestNewPasswordLengthAndAlphabet(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		p, err := newPassword()
		if err != nil || len(p) != 20 || strings.ContainsAny(p, "0O1lI") {
			t.Fatal(p, err)
		}
		seen[p] = true
	}
	if len(seen) != 100 {
		t.Fatal("duplicate passwords")
	}
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newAccts(t *testing.T) (*accountStore, *clock, map[string]string) {
	t.Helper()
	ck := &clock{time.Unix(1_800_000_000, 0)}
	s := newAccountStore(newState(t), ck.now)
	creds, err := s.initAccounts(false)
	if err != nil {
		t.Fatal(err)
	}
	pw := map[string]string{}
	for _, c := range creds {
		pw[c.Identity] = c.Password
	}
	return s, ck, pw
}

func TestInitAccountsCreatesAllAndRefusesTwice(t *testing.T) {
	s, _, pw := newAccts(t)
	if len(pw) != 16 {
		t.Fatalf("%d accounts", len(pw))
	}
	if _, err := s.initAccounts(false); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatal(err)
	}
	creds, err := s.initAccounts(true)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range creds {
		if c.Password == pw[c.Identity] {
			t.Fatal("password reused on reset")
		}
	}
	if _, err := s.authenticate("lged-pe1", pw["lged/pe1"], "c"); !errors.Is(err, errBadLogin) {
		t.Fatalf("old password: %v", err)
	}
	var raw string
	b, _ := os.ReadFile(filepath.Join(s.st.root, "accounts.json"))
	raw = string(b)
	if strings.Contains(raw, creds[0].Password) {
		t.Fatal("plaintext password stored")
	}
}

func TestAccountLockoutAfter5Failures(t *testing.T) {
	s, ck, pw := newAccts(t)
	for i := range 5 {
		if _, err := s.authenticate("lged-pe1", "bad", "10.0.0."+string(rune('1'+i))); !errors.Is(err, errBadLogin) {
			t.Fatal(err)
		}
	}
	_, err := s.authenticate("lged-pe1", pw["lged/pe1"], "10.0.0.9")
	var le *lockedError
	if !errors.As(err, &le) || le.Client {
		t.Fatalf("err = %v", err)
	}
	ck.t = ck.t.Add(15*time.Minute + time.Second)
	a, err := s.authenticate("lged-pe1", pw["lged/pe1"], "10.0.0.9")
	if err != nil || a.Failed != 0 || a.Identity != "lged/pe1" {
		t.Fatal(a, err)
	}
}

func TestClientLockoutAfter20Failures(t *testing.T) {
	s, _, pw := newAccts(t)
	users := []string{"lged-pe1", "lged-tec1", "lged-hope1", "nobody"}
	for i := range 20 {
		_, _ = s.authenticate(users[i%len(users)], "bad", "203.0.113.9")
	}
	_, err := s.authenticate("lged-eng1", pw["lged/eng1"], "203.0.113.9")
	var le *lockedError
	if !errors.As(err, &le) || !le.Client {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.authenticate("lged-pe1", pw["lged/pe1"], "198.51.100.1"); err == nil {
		t.Fatal("pe1 should be locked for everyone after 5 failures")
	}
	if _, err := s.authenticate("lged-eng1", pw["lged/eng1"], "198.51.100.1"); err != nil {
		t.Fatalf("other client must not be affected: %v", err)
	}
}

func TestUnknownUserCountsOnlyAgainstClient(t *testing.T) {
	s, _, pw := newAccts(t)
	for range 10 {
		if _, err := s.authenticate("nobody", "x", "203.0.113.9"); !errors.Is(err, errBadLogin) {
			t.Fatal(err)
		}
	}
	if _, err := s.authenticate("lged-pe1", pw["lged/pe1"], "198.51.100.1"); err != nil {
		t.Fatal(err)
	}
	m, _ := s.load()
	if len(m) != 16 {
		t.Fatal("unknown user created an account")
	}
}

func TestClientFailuresExpire(t *testing.T) {
	s, ck, pw := newAccts(t)
	for range 19 {
		_, _ = s.authenticate("nobody", "x", "203.0.113.9")
	}
	ck.t = ck.t.Add(16 * time.Minute)
	_, _ = s.authenticate("nobody", "x", "203.0.113.9")
	if _, err := s.authenticate("lged-pe1", pw["lged/pe1"], "203.0.113.9"); err != nil {
		t.Fatal(err)
	}
}

func TestAccountsCLIWritesSheetNotStdout(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	var out bytes.Buffer
	stdout = &out
	t.Cleanup(func() { stdout = os.Stdout })
	if err := run([]string{"accounts", "init", "--state", dir}); err != nil {
		t.Fatal(err)
	}
	sheet := filepath.Join(filepath.Dir(dir), "account-sheet.txt")
	if out.String() != "account sheet: "+sheet+"\n" {
		t.Fatalf("stdout %q", out.String())
	}
	b, err := os.ReadFile(sheet)
	fi, _ := os.Stat(sheet)
	if err != nil || fi.Mode().Perm() != 0o600 || !strings.Contains(string(b), "lged-pe1") || !strings.Contains(string(b), "Hand this sheet over in person") {
		t.Fatalf("sheet %v %v", fi, err)
	}
	if err := run([]string{"accounts", "init", "--state", dir}); err == nil {
		t.Fatal("second init must fail")
	}
	if err := os.WriteFile(filepath.Join(dir, "sessions.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"accounts", "reset-passwords", "--state", dir, "--sheet", filepath.Join(t.TempDir(), "s.txt")}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sessions.json")); !os.IsNotExist(err) {
		t.Fatal("reset-passwords must delete sessions.json")
	}
	if run([]string{"accounts", "bogus"}) == nil {
		t.Fatal("usage error expected")
	}
}

func TestRosterMatchesSpec(t *testing.T) {
	want := "lged/pe1 lged/tec1 lged/hope1 lged/eng1 lged/toc1 bppa/toc-bppa cag/toc-cag acc/toc-acc bcc/toc-bcc bppa/bidder1 bppa/bidder2 bb/bank1 bppa/registrar1 bppa/panel1 civil/monitor1 cag/auditor1"
	var got []string
	for _, e := range roster {
		if e.Login {
			got = append(got, e.Identity)
		}
	}
	if strings.Join(got, " ") != want {
		t.Fatal(got)
	}
	for _, id := range simulatedBidders {
		if e, ok := rosterByIdentity(id); !ok || e.Login {
			t.Fatal(id)
		}
		if _, ok := rosterByUser(username(id)); ok {
			t.Fatal("simulated bidder has a login")
		}
	}
	if e, ok := rosterByUser("lged-pe1"); !ok || e.Role != "PE_OFFICIAL" || username("lged/pe1") != "lged-pe1" {
		t.Fatal(e)
	}
	if strings.Join(tocHolders, ",") != "lged/toc1,bppa/toc-bppa,cag/toc-cag,acc/toc-acc,bcc/toc-bcc" {
		t.Fatal(tocHolders)
	}
}
