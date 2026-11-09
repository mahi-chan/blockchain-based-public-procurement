package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	gwpb "github.com/hyperledger/fabric-protos-go-apiv2/gateway"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"pcbd/internal/fabric"
	"pcbd/internal/ipfs"
	"pcbd/internal/sealed"
)

type call struct {
	Identity, Fn string
	Args         []string
}

// fakeGW is the test double of the custodial gateway: data and errs are keyed "identity|Fn|arg1|arg2".
type fakeGW struct {
	mu    sync.Mutex
	data  map[string]string
	errs  map[string]error
	subs  []call
	attrs map[string]string // "bppa/bidder1|bidderId" -> "B001"
	n     int
}

func newFakeGW() *fakeGW {
	return &fakeGW{data: map[string]string{}, errs: map[string]error{}, attrs: map[string]string{"bppa/bidder1|bidderId": "B001", "bppa/bidder2|bidderId": "B002", "bppa/bidder3|bidderId": "B003", "bppa/bidder4|bidderId": "B004", "bppa/bidder5|bidderId": "B005"}}
}

func gwKey(identity, fn string, args []string) string {
	return strings.Join(append([]string{identity, fn}, args...), "|")
}

func (f *fakeGW) Evaluate(identity, fn string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := gwKey(identity, fn, args)
	if err, ok := f.errs[k]; ok {
		return nil, err
	}
	if v, ok := f.data[k]; ok {
		return []byte(v), nil
	}
	return nil, status.Error(codes.Unknown, "not found: "+k) // a chaincode-level miss, not an outage
}

func (f *fakeGW) Submit(identity, fn string, args ...string) (fabric.TxResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subs = append(f.subs, call{identity, fn, args})
	if err, ok := f.errs[gwKey(identity, fn, args)]; ok {
		return fabric.TxResult{}, err
	}
	f.n++
	if fn == "SubmitBid" && len(args) == 3 { // the chain now holds the bid
		bidder, _ := f.attrs[identity+"|bidderId"]
		f.data[gwKey(identity, "GetBid", []string{args[0], bidder})] = `{"bidderID":"` + bidder + `","status":"COMMITTED","commitment":"` + args[1] + `"}`
	}
	return fabric.TxResult{Payload: []byte(f.data[gwKey(identity, fn, args)]), TxID: fmt.Sprintf("%064x", f.n), Block: uint64(f.n)}, nil
}

// SubmitDemo has no roster check, like the real pool's demo path.
func (f *fakeGW) SubmitDemo(identity, fn string, args ...string) (fabric.TxResult, error) {
	return f.Submit(identity, fn, args...)
}

func (f *fakeGW) Attribute(identity, name string) (string, error) {
	if v, ok := f.attrs[identity+"|"+name]; ok {
		return v, nil
	}
	return "", fmt.Errorf("no attribute %s", name)
}

// Admin serves qscc reads from data keyed "<org>/Admin|Fn|arg".
func (f *fakeGW) Admin(org string) (evaluator, error) {
	return adminEval{f, org + "/Admin"}, nil
}

type adminEval struct {
	f  *fakeGW
	id string
}

func (a adminEval) Evaluate(fn string, args ...string) ([]byte, error) {
	return a.f.Evaluate(a.id, fn, args...)
}

var (
	_ gateway = (*fakeGW)(nil)
	_ gateway = (*pool)(nil)
	_ store   = ipfs.Kubo{}
)

var (
	acctTemplate     string // accounts.json of a once-initialised state dir (argon2 is slow; share the hashes)
	acctTemplatePW   map[string]string
	acctTemplateOnce sync.Once
)

// newTestPortal returns a portal on a fresh state dir with all accounts, plus identity -> password.
func newTestPortal(t *testing.T) (*portal, *fakeGW, map[string]string) {
	t.Helper()
	acctTemplateOnce.Do(func() {
		dir := filepath.Join(os.TempDir(), fmt.Sprintf("pcbd-test-accts-%d", os.Getpid()))
		_ = os.RemoveAll(dir)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		st, _ := openState(dir)
		creds, err := newAccountStore(st, time.Now).initAccounts(false)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(filepath.Join(dir, accountsFile))
		acctTemplate, acctTemplatePW = string(b), map[string]string{}
		for _, c := range creds {
			acctTemplatePW[c.Identity] = c.Password
		}
		_ = os.RemoveAll(dir)
	})
	st := newState(t)
	if err := os.WriteFile(filepath.Join(st.root, accountsFile), []byte(acctTemplate), 0o600); err != nil {
		t.Fatal(err)
	}
	clk := &clock{time.Unix(1_800_000_000, 0)}
	p, err := newPortal(st, &api{idx: map[string]*entry{}}, clk.now)
	if err != nil {
		t.Fatal(err)
	}
	pw := map[string]string{}
	for k, v := range acctTemplatePW {
		pw[k] = v
	}
	gw := newFakeGW()
	p.gw, p.ipfs, p.ts, p.bank = gw, newMemStore(), timescales["showcase"], &fakeBank{}
	return p, gw, pw
}

func (p *portal) handler() http.Handler {
	m := http.NewServeMux()
	p.register(m)
	return secure(m)
}

// login opens a session for identity directly (the login form is tested separately) and returns its cookie.
func (p *portal) login(t *testing.T, identity string) *http.Cookie {
	t.Helper()
	id, _, err := p.sess.create(username(identity), p.accts.stamp(username(identity)))
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: sessionCookie, Value: id}
}

func postForm(t *testing.T, h http.Handler, path string, c *http.Cookie, csrf string, v url.Values) *httptest.ResponseRecorder {
	t.Helper()
	if v == nil {
		v = url.Values{}
	}
	if csrf != "" {
		v.Set("csrf", csrf)
	}
	req := httptest.NewRequest("POST", path, strings.NewReader(v.Encode()))
	req.Host = "example.com"
	req.Header.Set("Origin", "http://example.com")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if c != nil {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func getAs(t *testing.T, h http.Handler, path string, c *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	req.Host = "example.com"
	if c != nil {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func csrfOf(t *testing.T, body string) string {
	t.Helper()
	m := csrfRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no csrf field in %s", body)
	}
	return m[1]
}

func cookieNamed(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func chmod(p string, m os.FileMode) error { return os.Chmod(p, m) }

func saveTestSecret(dir, tender, bidder string, price int64) error {
	return sealed.SaveSecret(dir, sealed.Secret{TenderID: tender, BidderID: bidder, Price: price, Salt: strings.Repeat("a", 64)}, false)
}

// memStore is an in-memory IPFS.
type memStore struct {
	mu   sync.Mutex
	objs map[string][]byte
	adds int
}

func newMemStore() *memStore { return &memStore{objs: map[string][]byte{}} }

func (m *memStore) Add(b []byte) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.adds++
	sum := sha256.Sum256(b)
	cid := "bafy" + hex.EncodeToString(sum[:])[:30]
	m.objs[cid] = append([]byte(nil), b...)
	return cid, nil
}

func (m *memStore) Cat(cid string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b, ok := m.objs[cid]; ok {
		return b, nil
	}
	return nil, fmt.Errorf("not found: %s", cid)
}

// act posts an action form as identity (fetching a CSRF token first) and returns the response.
func (p *portal) act(t *testing.T, identity, path string, v url.Values) *httptest.ResponseRecorder {
	t.Helper()
	c := p.login(t, identity)
	tok := csrfOf(t, getAs(t, p.handler(), "/inbox", c).Body.String())
	return postForm(t, p.handler(), path, c, tok, v)
}

// fakeBank records guarantee and performance requests.
type fakeBank struct {
	mu    sync.Mutex
	calls []string
	err   error
}

func (f *fakeBank) Guarantee(tender, bidder string, amount, validUntil int64) (bankReceipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return bankReceipt{}, f.err
	}
	f.calls = append(f.calls, fmt.Sprintf("G|%s|%s|%d|%d", tender, bidder, amount, validUntil))
	return bankReceipt{Ref: "BG-1", ChainRef: "chain-BG-1", TxStatus: "VALID"}, nil
}

func (f *fakeBank) Performance(tender string, amount int64) (bankReceipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return bankReceipt{}, f.err
	}
	f.calls = append(f.calls, fmt.Sprintf("P|%s|%d", tender, amount))
	return bankReceipt{Ref: "PS-1", ChainRef: "chain-PS-1", TxStatus: "VALID"}, nil
}

var _ bankAPI = (*fakeBank)(nil)

// ccErr is a chaincode refusal as the gateway delivers it: Aborted with the endorsing peer's message in the details.
func ccErr(msg string) error {
	st, _ := status.New(codes.Aborted, "failed to endorse").WithDetails(&gwpb.ErrorDetail{MspId: "LGEDMSP", Message: "chaincode response 500, " + msg})
	return st.Err()
}
