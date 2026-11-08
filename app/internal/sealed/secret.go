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
		return fmt.Errorf("secret directory %s has group/world permissions %v; run chmod 700 on it or choose another --secrets directory", dir, st.Mode().Perm())
	}
	return nil
}

// SaveSecret writes <dir>/<tender>-<bidder>.json with mode 0600 (dir 0700).
// Unless force is set it refuses, atomically, to replace an existing secret:
// losing the salt of a bid that is already on chain makes the bid unrevealable.
func SaveSecret(dir string, s Secret, force bool) error {
	path, err := secretPath(dir, s.TenderID, s.BidderID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := checkDirMode(dir); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if !force {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("secret already exists for %s/%s at %s (use --force to overwrite; the old salt is lost)", s.TenderID, s.BidderID, path)
		}
		if err != nil {
			return err
		}
		_, werr := f.Write(data)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			os.Remove(path) // never leave a truncated secret behind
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
	data, err := os.ReadFile(path)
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
