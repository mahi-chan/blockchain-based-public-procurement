// Package ipfs is a minimal client for the Kubo HTTP RPC API (POST only).
// Bid packages and tender documents are stored there; only their CIDs go on chain.
package ipfs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	// DefaultAPI is the Kubo RPC address published by network/compose/compose-ipfs.yaml.
	DefaultAPI = "http://127.0.0.1:5001"
	// MaxObjectSize bounds what Add sends and Cat accepts (bid packages are a few hundred bytes).
	MaxObjectSize  = 8 << 20
	defaultTimeout = 30 * time.Second
)

// cidRe accepts base32/base58 CIDs; it keeps anything that could alter the query string out.
var cidRe = regexp.MustCompile(`^[A-Za-z0-9]{1,256}$`)

// Kubo talks to one Kubo node. The zero Timeout means 30 seconds per request.
type Kubo struct {
	API     string
	Timeout time.Duration
}

func (k Kubo) base() string {
	if k.API == "" {
		return DefaultAPI
	}
	return strings.TrimRight(k.API, "/")
}

func (k Kubo) client() *http.Client {
	t := k.Timeout
	if t <= 0 {
		t = defaultTimeout
	}
	return &http.Client{Timeout: t}
}

func (k Kubo) post(path string, q url.Values, contentType string, body io.Reader) ([]byte, error) {
	u := k.base() + path + "?" + q.Encode()
	req, err := http.NewRequest(http.MethodPost, u, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := k.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("IPFS node %s unreachable: %w (is network/compose/compose-ipfs.yaml up?)", k.base(), err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxObjectSize+1))
	if err != nil {
		return nil, fmt.Errorf("IPFS node %s: reading response: %w", k.base(), err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(data))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return nil, fmt.Errorf("IPFS %s returned HTTP %d: %s", path, resp.StatusCode, msg)
	}
	if len(data) > MaxObjectSize {
		return nil, fmt.Errorf("IPFS %s: response is larger than %d bytes", path, MaxObjectSize)
	}
	return data, nil
}

// Add stores data as a CIDv1 object and pins it.
func (k Kubo) Add(data []byte) (string, error) {
	if len(data) > MaxObjectSize {
		return "", fmt.Errorf("object is larger than %d bytes", MaxObjectSize)
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "object")
	if err != nil {
		return "", err
	}
	if _, err := fw.Write(data); err != nil {
		return "", err
	}
	if err := mw.Close(); err != nil {
		return "", err
	}
	out, err := k.post("/api/v0/add", url.Values{"cid-version": {"1"}, "pin": {"true"}}, mw.FormDataContentType(), &buf)
	if err != nil {
		return "", err
	}
	var res struct{ Hash string }
	if err := json.NewDecoder(bytes.NewReader(out)).Decode(&res); err != nil {
		return "", fmt.Errorf("IPFS add: unexpected response: %w", err)
	}
	if !cidRe.MatchString(res.Hash) {
		return "", errors.New("IPFS add: response has no valid CID")
	}
	return res.Hash, nil
}

// Cat returns the content behind a CID.
func (k Kubo) Cat(cid string) ([]byte, error) {
	if !cidRe.MatchString(cid) {
		return nil, fmt.Errorf("invalid CID %q", cid)
	}
	return k.post("/api/v0/cat", url.Values{"arg": {cid}}, "", nil)
}
