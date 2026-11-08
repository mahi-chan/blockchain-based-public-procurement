package sealed

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sample() Secret {
	return Secret{TenderID: "T1", BidderID: "B001", Price: 950000, Salt: testSalt,
		Commitment: BidCommitment("T1", "B001", 950000, testSalt)}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "secrets")
	s := sample()
	if err := SaveSecret(dir, s, false); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dir, hex.EncodeToString([]byte("T1"))+"-"+hex.EncodeToString([]byte("B001"))+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v", st.Mode().Perm())
	}
	dst, _ := os.Stat(dir)
	if dst.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", dst.Mode().Perm())
	}
	got, err := LoadSecret(dir, "T1", "B001")
	if err != nil || got != s {
		t.Fatalf("got %+v err %v", got, err)
	}
}

func TestSealRefusesToOverwriteSecret(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "s")
	s := sample()
	if err := SaveSecret(dir, s, false); err != nil {
		t.Fatal(err)
	}
	s2 := s
	s2.Price = 1
	err := SaveSecret(dir, s2, false)
	if err == nil || !strings.Contains(err.Error(), "secret already exists") {
		t.Fatalf("err = %v", err)
	}
	got, _ := LoadSecret(dir, "T1", "B001")
	if got.Price != 950000 {
		t.Fatal("original secret was overwritten")
	}
	if err := SaveSecret(dir, s2, true); err != nil {
		t.Fatal(err)
	}
	got, _ = LoadSecret(dir, "T1", "B001")
	if got.Price != 1 {
		t.Fatal("force did not overwrite")
	}
}

func TestSaveSecretRejectsPathTraversal(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "s")
	s := sample()
	s.TenderID = "../evil"
	if err := SaveSecret(dir, s, false); err == nil {
		t.Fatal("expected error for path separator in tender ID")
	}
	if _, err := LoadSecret(dir, "a/b", "B001"); err == nil {
		t.Fatal("expected error on load")
	}
}

func TestLoadMissingSecret(t *testing.T) {
	_, err := LoadSecret(filepath.Join(t.TempDir(), "none"), "T1", "B001")
	if err == nil || !strings.Contains(err.Error(), "no secret") {
		t.Fatalf("err = %v", err)
	}
}

func TestSecretStringHidesSalt(t *testing.T) {
	out := sample().String()
	if strings.Contains(out, testSalt) {
		t.Fatal("String() leaks the salt")
	}
}

func TestSecretNamesDoNotCollide(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "s")
	a := Secret{TenderID: "A-B", BidderID: "C", Price: 1, Salt: testSalt}
	b := Secret{TenderID: "A", BidderID: "B-C", Price: 2, Salt: testSalt}
	if err := SaveSecret(dir, a, false); err != nil {
		t.Fatal(err)
	}
	if err := SaveSecret(dir, b, false); err != nil {
		t.Fatalf("distinct (tender,bidder) pairs must not share a file: %v", err)
	}
	ga, _ := LoadSecret(dir, "A-B", "C")
	gb, _ := LoadSecret(dir, "A", "B-C")
	if ga.Price != 1 || gb.Price != 2 {
		t.Fatalf("got %+v %+v", ga, gb)
	}
}

func TestLooseSecretDirRefused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "loose")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	err := SaveSecret(dir, sample(), false)
	if err == nil || !strings.Contains(err.Error(), "permissions") {
		t.Fatalf("err = %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatal("a secret was written into a group/world accessible directory")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := SaveSecret(dir, sample(), false); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRefusesLooseSecretDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "s")
	if err := SaveSecret(dir, sample(), false); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := LoadSecret(dir, "T1", "B001")
	if err == nil || !strings.Contains(err.Error(), "permissions") {
		t.Fatalf("err = %v", err)
	}
}

func TestWritePrivateFileModesAndRefusal(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shares")
	if err := WritePrivateFile(dir, "share-a.json", []byte("one"), false); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(filepath.Join(dir, "share-a.json"))
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v", st.Mode().Perm())
	}
	sd, _ := os.Stat(dir)
	if sd.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", sd.Mode().Perm())
	}
	if err := WritePrivateFile(dir, "share-a.json", []byte("two"), false); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("overwrite without force: %v", err)
	}
	if err := WritePrivateFile(dir, "share-a.json", []byte("two"), true); err != nil {
		t.Fatal(err)
	}
	got, err := ReadPrivateFile(filepath.Join(dir, "share-a.json"))
	if err != nil || string(got) != "two" {
		t.Fatalf("read back: %q %v", got, err)
	}
}

func TestWritePrivateFileRejectsBadNamesAndOpenDirs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	for _, n := range []string{"", "../x", "a/b", ".hidden"} {
		if err := WritePrivateFile(dir, n, nil, false); err == nil {
			t.Errorf("name %q accepted", n)
		}
	}
	open := t.TempDir()
	if err := os.Chmod(open, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WritePrivateFile(open, "x.json", []byte("x"), false); err == nil {
		t.Error("write into a world-readable directory accepted")
	}
}

func TestReadPrivateFileRefusesOpenPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	if err := WritePrivateFile(dir, "s.json", []byte("x"), false); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "s.json")
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPrivateFile(p); err == nil || !strings.Contains(err.Error(), "permissions") {
		t.Fatalf("0644 file read: %v", err)
	}
	if _, err := ReadPrivateFile(filepath.Join(dir, "missing.json")); err == nil {
		t.Error("missing file read succeeded")
	}
}

func TestSecretExists(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "s")
	ok, err := SecretExists(dir, "T1", "B001")
	if err != nil || ok {
		t.Fatalf("empty store: %v %v", ok, err)
	}
	if err := SaveSecret(dir, sample(), false); err != nil {
		t.Fatal(err)
	}
	if ok, err := SecretExists(dir, "T1", "B001"); err != nil || !ok {
		t.Fatalf("after save: %v %v", ok, err)
	}
	if _, err := SecretExists(dir, "../x", "B001"); err == nil {
		t.Error("bad ID accepted")
	}
}
