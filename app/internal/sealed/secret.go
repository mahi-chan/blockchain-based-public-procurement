package sealed

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Secret is what a bidder (or the TEC chair, for the estimate) must keep to
// open a commitment later. It is stored locally and never sent to the chain
// before the reveal.
type Secret struct {
	TenderID   string
	BidderID   string
	Price      int64
	Salt       string
	Commitment string
	PackageCID string
}

// String omits the salt so a Secret that ends up in a log line does not leak it.
func (s Secret) String() string {
	return fmt.Sprintf("Secret{tender=%s bidder=%s commitment=%s}", s.TenderID, s.BidderID, s.Commitment)
}

func secretPath(dir, tenderID, bidderID string) (string, error) {
	for _, v := range []string{tenderID, bidderID} {
		if v == "" || strings.ContainsAny(v, `/\`) || strings.Contains(v, "..") {
			return "", fmt.Errorf("invalid identifier %q for secret file name", v)
		}
	}
	// Hex-encode both IDs so that ("A-B","C") and ("A","B-C") cannot share a file.
	return filepath.Join(dir, hex.EncodeToString([]byte(tenderID))+"-"+hex.EncodeToString([]byte(bidderID))+".json"), nil
}

// checkDirMode refuses a secret directory that is accessible to group or others.
func checkDirMode(dir string) error {
	st, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if st.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("the directory %s (it holds bid secrets or opening-key shares) has group/world permissions %v; run chmod 700 %s or choose another directory", dir, st.Mode().Perm(), dir)
	}
	return nil
}

// writePrivate writes data to path (inside dir, which is created 0700 and must
// not be group/world accessible) with mode 0600. Unless force is set it refuses,
// atomically, to replace an existing file and returns an error wrapping fs.ErrExist.
func writePrivate(dir, path string, data []byte, force bool) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := checkDirMode(dir); err != nil {
		return err
	}
	if !force {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- path is the caller's private-store file (fixed dir + hex-encoded IDs or an operator-chosen share path); O_EXCL, 0600
		if err != nil {
			return err
		}
		_, werr := f.Write(data)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			os.Remove(path) // never leave a truncated file behind
			return werr
		}
		return nil
	}
	tmp, err := os.CreateTemp(dir, ".secret-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// SaveSecret writes <dir>/<tender>-<bidder>.json with mode 0600 (dir 0700).
// Unless force is set it refuses, atomically, to replace an existing secret:
// losing the salt of a bid that is already on chain makes the bid unrevealable.
func SaveSecret(dir string, s Secret, force bool) error {
	path, err := secretPath(dir, s.TenderID, s.BidderID)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	err = writePrivate(dir, path, data, force)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("secret already exists for %s/%s at %s (use --force to overwrite; the old salt is lost)", s.TenderID, s.BidderID, path)
	}
	return err
}

// SecretExists reports whether a secret file for the bid is already stored, so a
// caller can refuse before doing irreversible work (SaveSecret still refuses
// atomically).
func SecretExists(dir, tenderID, bidderID string) (bool, error) {
	path, err := secretPath(dir, tenderID, bidderID)
	if err != nil {
		return false, err
	}
	_, err = os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func privateName(name string) error {
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return fmt.Errorf("invalid file name %q", name)
	}
	return nil
}

// WritePrivateFile stores key material (opening-key shares) as dir/name with
// mode 0600 in a 0700 directory, with the same checks as the bid secret store.
// An existing file is replaced only if force is set.
func WritePrivateFile(dir, name string, data []byte, force bool) error {
	if err := privateName(name); err != nil {
		return err
	}
	path := filepath.Join(dir, name)
	err := writePrivate(dir, path, data, force)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s already exists (use --force to overwrite)", path)
	}
	return err
}

// ReadPrivateFile reads a file written by WritePrivateFile and refuses it if the
// file or its directory is accessible to group or others.
func ReadPrivateFile(path string) ([]byte, error) {
	if err := checkDirMode(filepath.Dir(path)); err != nil {
		return nil, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("the share/secret file %s has group/world permissions %v; run chmod 600 %s", path, st.Mode().Perm(), path)
	}
	return os.ReadFile(path) // #nosec G304 -- operator-chosen share/secret file (CLI flag); mode of file and dir checked above
}

// LoadSecret reads a secret saved by SaveSecret.
func LoadSecret(dir, tenderID, bidderID string) (Secret, error) {
	var s Secret
	path, err := secretPath(dir, tenderID, bidderID)
	if err != nil {
		return s, err
	}
	if err := checkDirMode(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return s, err
	}
	data, err := os.ReadFile(path) // #nosec G304 -- path built by secretPath from the store dir and hex-encoded, validated IDs
	if errors.Is(err, fs.ErrNotExist) {
		return s, fmt.Errorf("no secret for %s/%s in %s", tenderID, bidderID, dir)
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("corrupt secret file %s: %w", path, err)
	}
	return s, nil
}
