package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	gwpb "github.com/hyperledger/fabric-protos-go-apiv2/gateway"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"pcbd/internal/fabric"
)

// notCommitted reports whether err proves the transaction is not on the ledger: the commit was refused, or the
// endorsing peers' chaincode rejected it. Any other failure (orderer trouble, timeouts, a down gateway) leaves the
// outcome unknown, and callers must then keep whatever they would need to finish or check the transaction later.
func notCommitted(err error) bool {
	var cf *fabric.CommitFailure
	if errors.As(err, &cf) {
		return true
	}
	st, ok := status.FromError(err)
	if !ok {
		return false
	}
	switch st.Code() {
	case codes.InvalidArgument, codes.FailedPrecondition:
		return true
	case codes.Aborted:
		for _, d := range st.Details() {
			if ed, ok := d.(*gwpb.ErrorDetail); ok && strings.Contains(ed.GetMessage(), "chaincode response") {
				return true
			}
		}
	}
	return false
}

func hasChaincodeDetail(st *status.Status) bool {
	for _, d := range st.Details() {
		if ed, ok := d.(*gwpb.ErrorDetail); ok && ed.GetMessage() != "" {
			return true
		}
	}
	return false
}

type errKind int

const (
	errChaincode   errKind = iota // the chaincode (or the commit) refused: show its message
	errUnavailable                // anything else: gateway, peer or network trouble; show a generic notice, log the detail
)

// classify sorts an error into a chaincode refusal (user-visible text) or an outage (generic text).
func classify(err error) (string, errKind) {
	var br *bankRefusal
	if errors.As(err, &br) {
		return br.Msg, errChaincode
	}
	var cf *fabric.CommitFailure
	if errors.As(err, &cf) {
		return fabric.ErrorMessage(err), errChaincode
	}
	if st, ok := status.FromError(err); ok {
		switch st.Code() {
		case codes.Aborted, codes.InvalidArgument, codes.FailedPrecondition:
			return fabric.ErrorMessage(err), errChaincode
		case codes.Unknown, codes.NotFound:
			// the chaincode's own text travels in the status details; without it the message may carry gateway
			// internals (peer addresses), so the user gets a plain sentence and the server log has the rest
			if hasChaincodeDetail(st) {
				return fabric.ErrorMessage(err), errChaincode
			}
			return "The ledger refused the request.", errChaincode
		}
	}
	return "", errUnavailable
}

// field describes one input of an action form. Kind is text, number, textarea, select, hidden or info (display only).
type field struct {
	Name, Label, Hint, Kind string
	Options                 []string
	Required                bool
	Max                     int
}

type form map[string]string

type txRef struct {
	Label, TxID string
	Block       uint64
}

// confirmation is what the done page shows once after success (kept in the session across the redirect).
type confirmation struct {
	Action, TenderID, Signer string
	Txs                      []txRef
	Notes                    []string
	At                       int64
}

// action is one step of the journey: a GET form and a POST that runs it as the signed-in identity.
type action struct {
	Name, Title, Intro string
	Roles              []string
	Custodial          bool
	Fields             func(p *portal, u *user, id, sub string) ([]field, form)
	Run                func(p *portal, u *user, id, sub string, in form) (confirmation, []fieldError, error)
}

var actions = map[string]*action{}

func registerAction(a *action) { actions[a.Name] = a }

// statusError lets Run pick the HTTP status of a refusal that is not a chaincode error (for example 409 for a repeat).
type statusError struct {
	Code int
	Msg  string
}

func (e *statusError) Error() string { return e.Msg }

const unavailableMsg = "The ledger is temporarily unavailable. Nothing was recorded. Try again in a minute."

type fieldRow struct {
	field
	Value, Err string
	Describe   string
}

type actionData struct {
	A      *action
	Path   string
	Rows   []fieldRow
	Custod bool
}

func actionPath(name, id, sub string) string {
	p := "/act/" + name
	if id != "" {
		p += "/" + id
		if sub != "" {
			p += "/" + sub
		}
	}
	return p
}

// lookup resolves the request to an action the user may use; the role check is a UI guard (the chaincode decides).
func (p *portal) lookup(w http.ResponseWriter, r *http.Request, u *user) (a *action, id, sub string, ok bool) {
	a = actions[r.PathValue("name")]
	id, sub = r.PathValue("id"), r.PathValue("sub")
	if a == nil {
		p.fail(w, r, u, http.StatusNotFound, "Page not found", "There is no such step.")
		return nil, "", "", false
	}
	for _, v := range []string{id, sub} {
		if v != "" && !validID(v) {
			p.fail(w, r, u, http.StatusBadRequest, "Bad request", "That reference is not valid.")
			return nil, "", "", false
		}
	}
	if !contains(a.Roles, u.entry.Role) {
		p.fail(w, r, u, http.StatusForbidden, "This step is not yours", "This step belongs to "+strings.Join(roleNames(a.Roles), " or ")+". You are signed in as "+u.entry.Title+".")
		return nil, "", "", false
	}
	return a, id, sub, true
}

var roleTitles = map[string]string{rolePE: "the procuring entity officer", roleTEC: "the tender evaluation committee chair", roleHOPE: "the head of procuring entity",
	roleEngineer: "the engineer", roleTOC: "an opening committee member", roleBidder: "a bidder", roleBank: "the bank officer", roleRegistrar: "the registrar",
	rolePanel: "the review panel", roleMonitor: "the civil monitor", roleAuditor: "the auditor"}

func roleNames(roles []string) []string {
	out := make([]string, len(roles))
	for i, r := range roles {
		out[i] = roleTitles[r]
	}
	return out
}

func (p *portal) rows(fields []field, values form, errs []fieldError) []fieldRow {
	rows := make([]fieldRow, len(fields))
	for i, f := range fields {
		r := fieldRow{field: f, Value: values[f.Name]}
		for _, e := range errs {
			if e.Field == f.Name {
				r.Err = e.Message
				break
			}
		}
		var d []string
		if f.Hint != "" {
			d = append(d, "h-"+f.Name)
		}
		if r.Err != "" {
			d = append(d, "e-"+f.Name)
		}
		r.Describe = strings.Join(d, " ")
		rows[i] = r
	}
	return rows
}

func (p *portal) renderAction(w http.ResponseWriter, r *http.Request, u *user, code int, a *action, id, sub string, fields []field, values form, errs []fieldError) {
	p.render(w, r, code, "action", page{Title: a.Title, User: u, Errors: errs,
		Data: actionData{A: a, Path: actionPath(a.Name, id, sub), Rows: p.rows(fields, values, errs), Custod: a.Custodial}})
}

func (p *portal) actionGet(w http.ResponseWriter, r *http.Request, u *user) {
	a, id, sub, ok := p.lookup(w, r, u)
	if !ok {
		return
	}
	fields, defaults := a.Fields(p, u, id, sub)
	p.renderAction(w, r, u, http.StatusOK, a, id, sub, fields, defaults, nil)
}

func (p *portal) actionPost(w http.ResponseWriter, r *http.Request, u *user) {
	a, id, sub, ok := p.lookup(w, r, u)
	if !ok {
		return
	}
	if !p.checkCSRF(r, u) {
		p.fail(w, r, u, http.StatusForbidden, "Forbidden", "The form could not be checked. Go back, reload the page and try again.")
		return
	}
	fields, _ := a.Fields(p, u, id, sub)
	in, errs := readForm(r, fields)
	if len(errs) > 0 {
		p.renderAction(w, r, u, http.StatusBadRequest, a, id, sub, fields, in, errs)
		return
	}
	c, ferrs, err := a.Run(p, u, id, sub, in)
	if len(ferrs) > 0 {
		p.renderAction(w, r, u, http.StatusBadRequest, a, id, sub, fields, in, ferrs)
		return
	}
	if err != nil {
		code, msg := http.StatusServiceUnavailable, unavailableMsg
		var se *statusError
		if errors.As(err, &se) {
			code, msg = se.Code, se.Msg
		} else if m, kind := classify(err); kind == errChaincode {
			code, msg = http.StatusUnprocessableEntity, m
		}
		log.Printf("action %s as %s failed (%d): %s", a.Name, u.entry.Identity, code, fabric.ErrorMessage(err))
		errs := []fieldError{{"", msg}}
		for _, t := range c.Txs { // steps that committed before the failure must not vanish from the screen
			errs = append(errs, fieldError{"", "Already recorded before the problem: " + t.Label + " (transaction " + t.TxID + ")"})
		}
		p.renderAction(w, r, u, code, a, id, sub, fields, in, errs)
		return
	}
	if c.Signer == "" {
		c.Signer = u.entry.Identity
	}
	c.At = p.now().Unix()
	u.sess.Flash = &c
	if err := p.sess.save(u.sessID, u.sess); err != nil {
		log.Printf("save flash: %v", err)
	}
	var top uint64
	for _, t := range c.Txs {
		top = max(top, t.Block)
	}
	p.awaitPeers(top)
	http.Redirect(w, r, "/done", http.StatusSeeOther)
}

// readForm reads and checks the declared fields (size, required, select options); Run does the semantic checks.
func readForm(r *http.Request, fields []field) (form, []fieldError) {
	in, bad := form{}, []fieldError(nil)
	for _, f := range fields {
		if f.Kind == "info" {
			continue
		}
		v := strings.TrimSpace(r.PostFormValue(f.Name))
		in[f.Name] = v
		switch {
		case v == "" && f.Required:
			bad = append(bad, fieldError{f.Name, "Enter " + strings.ToLower(f.Label)})
		case f.Max > 0 && utf8.RuneCountInString(v) > f.Max:
			bad = append(bad, fieldError{f.Name, f.Label + " must be " + strconv.Itoa(f.Max) + " characters or fewer"})
		case f.Kind == "select" && v != "" && !contains(f.Options, v):
			bad = append(bad, fieldError{f.Name, "Choose one of the listed values for " + strings.ToLower(f.Label)})
		}
	}
	return in, bad
}

func (p *portal) donePage(w http.ResponseWriter, r *http.Request, u *user) {
	c := u.sess.Flash
	if c != nil {
		u.sess.Flash = nil
		if err := p.sess.save(u.sessID, u.sess); err != nil {
			log.Printf("clear flash: %v", err)
		}
	}
	p.render(w, r, http.StatusOK, "done", page{Title: "Done", User: u, Data: c})
}

type healthProbe interface {
	orderersUp() (up, total int)
	peerHeights(fresh bool) []peerHeight // fresh bypasses the cache: awaitPeers must see the current heights
}

type peerHeight struct {
	Org    string
	Height uint64
	OK     bool
}

const (
	peerPoll = 300 * time.Millisecond
	peerWait = 15 * time.Second
)

// awaitPeers waits (at most peerWait) until every reachable peer has committed block, so the next page, read through
// another organisation's peer, already shows the result. It never fails the action.
func (p *portal) awaitPeers(block uint64) {
	if p.health == nil || block == 0 {
		return
	}
	deadline := p.now().Add(peerWait)
	for p.now().Before(deadline) {
		synced := true
		for _, h := range p.health.peerHeights(true) {
			if h.OK && h.Height <= block {
				synced = false
			}
		}
		if synced {
			return
		}
		p.sleep(peerPoll)
	}
}

// parseAmount accepts only whole BDT written with digits: 1 to 10^12 (no separators, sign, exponent or spaces).
func parseAmount(s string) (int64, bool) {
	if s == "" || len(s) > 13 {
		return 0, false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	return v, err == nil && v >= 1 && v <= 1_000_000_000_000
}

func hashText(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func timeUTC(unix int64) time.Time { return time.Unix(unix, 0).UTC() }
