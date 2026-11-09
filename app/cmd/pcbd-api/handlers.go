package main

import (
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"pcbd/internal/fabric"
)

const maxBody = 64 << 10

// ledger is the part of fabric.Session the read handlers use (faked in tests).
type ledger interface {
	Evaluate(fn string, args ...string) ([]byte, error)
}

type api struct {
	led ledger
	tx  func(user, fn string, args []string) ([]byte, error) // nil unless --demo-actors
	web *portal                                              // nil when there is no state directory

	mu  sync.Mutex
	idx map[string]*entry // tenderID -> cached view, refreshed after an event for the tender
}

// entry caches what the list endpoints show, so public requests do not each cost gateway calls.
type entry struct {
	event string
	dirty bool
	row   tenderRow
	flags []json.RawMessage
	audit []auditEvent
}

// auditEvent is one chaincode event of a tender with the transaction that emitted it.
type auditEvent struct {
	Name, TxID string
	Block      uint64
}

const maxAudit = 500

func (a *api) routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/tenders", a.listTenders)
	m.HandleFunc("GET /api/tenders/{id}", a.read("GetTender"))
	m.HandleFunc("GET /api/tenders/{id}/bids", a.bids)
	m.HandleFunc("GET /api/tenders/{id}/flags", a.read("ListFlags"))
	m.HandleFunc("GET /api/tenders/{id}/complaints", a.read("ListComplaints"))
	m.HandleFunc("GET /api/tenders/{id}/seal", a.read("GetSeal"))
	m.HandleFunc("GET /api/tenders/{id}/proof", a.proof)
	m.HandleFunc("POST /api/verify", a.verify)
	m.HandleFunc("GET /api/flags", a.allFlags)
	m.HandleFunc("POST /api/tx/{fn}", a.demoTx)
	m.HandleFunc("GET /healthz", a.healthz)
	if a.web != nil {
		a.web.register(m)
	}
	m.Handle("GET /", http.FileServerFS(uiFS()))
	return secure(m)
}

// secure sets the browser hardening headers; the UI has no inline script or style.
func secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// healthz is what .cd/deploy.sh polls: any answer from the chaincode (even "not found") proves the ledger path works.
func (a *api) healthz(w http.ResponseWriter, _ *http.Request) {
	_, err := a.led.Evaluate("GetTender", "__healthz__")
	if err == nil || chaincodeAnswered(err) {
		writeJSON(w, 200, healthBody{"ok", "ok"})
		return
	}
	log.Println("healthz: ledger unavailable:", fabric.ErrorMessage(err))
	writeJSON(w, http.StatusServiceUnavailable, healthBody{"degraded", "unavailable"})
}

type healthBody struct {
	Status string `json:"status"`
	Ledger string `json:"ledger"`
}

// chaincodeAnswered reports whether err is a chaincode-level rejection (the peer and chaincode are up).
func chaincodeAnswered(err error) bool {
	if strings.Contains(fabric.ErrorMessage(err), "not found") {
		return true
	}
	if st, ok := status.FromError(err); ok {
		switch st.Code() {
		case codes.Aborted, codes.Unknown, codes.InvalidArgument, codes.FailedPrecondition, codes.NotFound:
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// fail maps chaincode rejections to 400 (not found: 404). Gateway-level failures return a generic 502;
// their detail (peer addresses, gRPC text) is only logged.
func fail(w http.ResponseWriter, err error) {
	msg := fabric.ErrorMessage(err)
	if strings.Contains(msg, "not found") {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": msg})
		return
	}
	if st, ok := status.FromError(err); ok {
		switch st.Code() {
		case codes.Aborted, codes.Unknown, codes.InvalidArgument, codes.FailedPrecondition, codes.NotFound:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
			return
		}
	}
	log.Println("gateway error:", msg)
	writeJSON(w, http.StatusBadGateway, map[string]string{"error": "ledger temporarily unavailable"})
}

func (a *api) eval(fn string, args ...string) (json.RawMessage, error) {
	b, err := a.led.Evaluate(fn, args...)
	if err != nil {
		return nil, err
	}
	if len(b) == 0 {
		b = []byte("null")
	}
	return b, nil
}

func (a *api) read(fn string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := a.eval(fn, r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, b)
	}
}

type tenderRow struct {
	TenderID  string `json:"tenderID"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	PEMSP     string `json:"peMSP"`
	ClosingAt int64  `json:"closingAt"`
	FlagCount int    `json:"flagCount"`
	LastEvent string `json:"lastEvent"`
}

// views returns the cached view of every indexed tender, loading those marked dirty. A tender that
// cannot be loaded is skipped (logged) so one bad tender does not fail the whole list.
func (a *api) views() []*entry {
	a.mu.Lock()
	ids := make([]string, 0, len(a.idx))
	for id := range a.idx {
		ids = append(ids, id)
	}
	a.mu.Unlock()
	sort.Strings(ids)
	var out []*entry
	for _, id := range ids {
		a.mu.Lock()
		e := a.idx[id]
		need := e.dirty
		ev := e.event
		a.mu.Unlock()
		if need {
			row, fl, err := a.load(id)
			if err != nil {
				log.Printf("tender %s skipped: %s", id, fabric.ErrorMessage(err))
				continue
			}
			row.LastEvent = ev
			a.mu.Lock()
			if cur := a.idx[id]; cur.event == ev { // no newer event arrived meanwhile
				cur.row, cur.flags, cur.dirty = row, fl, false
			}
			a.mu.Unlock()
		}
		a.mu.Lock()
		cp := *a.idx[id]
		a.mu.Unlock()
		if !cp.dirty {
			out = append(out, &cp)
		}
	}
	return out
}

func (a *api) load(id string) (tenderRow, []json.RawMessage, error) {
	var t tenderRow
	b, err := a.eval("GetTender", id)
	if err == nil {
		err = json.Unmarshal(b, &t)
	}
	if err != nil {
		return t, nil, err
	}
	var fl []json.RawMessage
	if b, err = a.eval("ListFlags", id); err == nil {
		err = json.Unmarshal(b, &fl)
	}
	t.TenderID, t.FlagCount = id, len(fl)
	return t, fl, err
}

func (a *api) listTenders(w http.ResponseWriter, _ *http.Request) {
	rows := []tenderRow{}
	for _, e := range a.views() {
		rows = append(rows, e.row)
	}
	writeJSON(w, 200, rows)
}

// bids passes through what the chaincode returns (it redacts for non-oversight callers). Before the tender
// is OPENED the API additionally reduces the answer to a count and the commitments, so a bidder can still
// check inclusion but no bidder identity or price can reach the portal even from a misbehaving ledger.
// openedOrLater lists the statuses (chaincode/model.go) from which bidder identities are public.
// FAILED is not included: a tender can fail before it was ever opened.
var openedOrLater = map[string]bool{"OPENED": true, "EVALUATED": true, "AWARD_PROPOSED": true, "UNDER_REVIEW": true, "AWARDED": true, "CONTRACTED": true}

func (a *api) bids(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	tb, err := a.eval("GetTender", id)
	var t struct{ Status string }
	if err == nil {
		err = json.Unmarshal(tb, &t)
	}
	if err != nil {
		fail(w, err)
		return
	}
	b, err := a.eval("ListBids", id)
	if err != nil {
		fail(w, err)
		return
	}
	if openedOrLater[t.Status] {
		writeJSON(w, 200, b)
		return
	}
	var bids []struct{ Commitment string }
	if err := json.Unmarshal(b, &bids); err != nil {
		fail(w, err)
		return
	}
	cs := make([]string, 0, len(bids))
	for _, x := range bids {
		cs = append(cs, x.Commitment)
	}
	sort.Strings(cs)
	writeJSON(w, 200, map[string]any{"count": len(cs), "commitments": cs})
}

func (a *api) proof(w http.ResponseWriter, r *http.Request) {
	c := r.URL.Query().Get("commitment")
	if c == "" {
		writeJSON(w, 400, map[string]string{"error": "commitment query parameter required"})
		return
	}
	b, err := a.eval("GetInclusionProof", r.PathValue("id"), c)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, b)
}

func (a *api) verify(w http.ResponseWriter, r *http.Request) {
	var in struct {
		TenderID   string          `json:"tenderID"`
		Commitment string          `json:"commitment"`
		Proof      json.RawMessage `json:"proof"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&in); err != nil {
		writeJSON(w, 400, map[string]string{"error": "bad request body"})
		return
	}
	if in.TenderID == "" || in.Commitment == "" || len(in.Proof) == 0 || string(in.Proof) == "null" {
		writeJSON(w, 400, map[string]string{"error": "tenderID, commitment and proof are required"})
		return
	}
	proof := string(in.Proof)
	var s string
	if json.Unmarshal(in.Proof, &s) == nil { // proof pasted as a JSON string
		proof = s
	}
	b, err := a.eval("VerifyInclusion", in.TenderID, in.Commitment, proof)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"included": string(b) == "true"})
}

func (a *api) allFlags(w http.ResponseWriter, _ *http.Request) {
	type flag struct {
		RaisedAt int64 `json:"raisedAt"`
		raw      json.RawMessage
	}
	var all []flag
	for _, e := range a.views() {
		for _, raw := range e.flags {
			f := flag{raw: raw}
			_ = json.Unmarshal(raw, &f)
			all = append(all, f)
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].RaisedAt > all[j].RaisedAt })
	out := make([]json.RawMessage, len(all))
	for i, f := range all {
		out[i] = f.raw
	}
	writeJSON(w, 200, out)
}

func (a *api) demoTx(w http.ResponseWriter, r *http.Request) {
	if a.tx == nil {
		http.NotFound(w, r)
		return
	}
	if h, _, err := net.SplitHostPort(r.Host); err != nil || !isLoopbackHost(h) { // DNS-rebinding guard
		writeJSON(w, 403, map[string]string{"error": "forbidden host"})
		return
	}
	// The peer itself must be local, and tunnel traffic (it arrives from 127.0.0.1 but carries Cf-Connecting-Ip) is refused.
	if !isLoopbackPeer(r) || r.Header.Get("Cf-Connecting-Ip") != "" {
		writeJSON(w, 403, map[string]string{"error": "forbidden client"})
		return
	}
	user := r.Header.Get("X-PCBD-User")
	var args []string
	if user == "" || json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&args) != nil {
		writeJSON(w, 400, map[string]string{"error": "X-PCBD-User header and a JSON array of string arguments required"})
		return
	}
	if _, _, err := fabric.ParseIdentity(user); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	b, err := a.tx(user, r.PathValue("fn"), args)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": fabric.ErrorMessage(err)})
		return
	}
	writeJSON(w, 200, map[string]string{"result": string(b)})
}

func isLoopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// checkListen refuses a non-loopback address unless public is set.
func checkListen(addr string, public bool) error {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if !public && !isLoopbackHost(h) {
		return errors.New("--listen " + addr + " is not a loopback address; pass --public to expose the portal")
	}
	return nil
}

// track feeds chaincode events into the tender index and marks the tender's cached view stale.
func (a *api) track(name string, payload []byte, txID string, block uint64) {
	var p struct {
		TenderID string `json:"tenderID"`
	}
	if json.Unmarshal(payload, &p) != nil || p.TenderID == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	e, known := a.idx[p.TenderID]
	if !known {
		if name != "TenderPublished" {
			return
		}
		e = &entry{}
		a.idx[p.TenderID] = e
	}
	e.event, e.dirty = name, true
	for _, x := range e.audit { // events are replayed from block 0 after every reconnect
		if x.TxID == txID && x.Name == name {
			return
		}
	}
	if len(e.audit) < maxAudit {
		e.audit = append(e.audit, auditEvent{name, txID, block})
	}
}
