package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"pcbd/internal/opening"
	"pcbd/internal/procure"
	"pcbd/internal/sealed"
)

// tenderMeta is what the portal remembers about a tender it published (the chain stores only the document hash).
type tenderMeta struct {
	DocCID, KeyHash, Title, Method string
	Amendments                     int
}

var minPeriodDays = map[string]int64{"RFQ": 7, "LTM": 14, "OTM": 28} // mirrors chaincode MinTenderPeriod in rule days

const thresholdOf = 3 // shares needed to open (spec: 3 of the 5 committee holders)

// tx submits as the signed-in identity and returns the reference the confirmation shows.
func (p *portal) tx(u *user, label, fn string, args ...string) (txRef, error) {
	r, err := p.gw.Submit(u.entry.Identity, fn, args...)
	return txRef{Label: label, TxID: r.TxID, Block: r.Block}, err
}

func atoiIn(s string, lo, hi int) (int, bool) {
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	v, err := strconv.Atoi(s)
	return v, err == nil && len(s) <= 6 && v >= lo && v <= hi
}

func (p *portal) readMeta(id string) (tenderMeta, error) {
	var m tenderMeta
	return m, p.st.readJSON("tenders/"+id+".json", &m)
}

func newTenderID(now int64) (string, error) {
	b := make([]byte, 2)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "T-" + timeUTC(now).Format("20060102") + "-" + strings.ToUpper(hex.EncodeToString(b)), nil
}

func (p *portal) estimateDir() (string, error) { return p.secretDir("lged") }

func init() {
	registerAction(&action{Name: "publish", Title: "Publish a new tender", Roles: []string{rolePE}, Custodial: true,
		Intro: "The demonstration server splits the opening key between the five opening committee holders (3 of 5 open it), publishes the tender document and commits to your official estimate.",
		Fields: func(p *portal, u *user, id, sub string) ([]field, form) {
			return []field{
					{Name: "title", Label: "Title", Kind: "text", Max: 120, Hint: "For example: Rural road resurfacing, Kulaura"},
					{Name: "method", Label: "Procurement method", Kind: "select", Options: []string{"RFQ", "LTM", "OTM"}},
					{Name: "estimate", Label: "Official estimate (BDT)", Kind: "number", Hint: "Whole BDT, digits only. It stays sealed until the evaluation."},
					{Name: "bidSecurity", Label: "Bid security amount (BDT)", Kind: "number"},
					{Name: "minBidders", Label: "Minimum number of bidders", Kind: "number"},
					{Name: "periodDays", Label: "Bidding period (rule days)", Kind: "number", Hint: "At least 7 for RFQ, 14 for LTM, 28 for OTM; the default adds 3 days. One rule day is " + strconv.FormatInt(p.ts.Day, 10) + " s on this system."},
				},
				form{"method": "RFQ", "bidSecurity": "10000", "minBidders": "3", "periodDays": "10"}
		},
		Run: runPublish})
	registerAction(&action{Name: "amend", Title: "Amend the tender", Roles: []string{rolePE}, Custodial: true,
		Intro: "Publishes an amended tender document (same opening key) and optionally extends the closing time.",
		Fields: func(p *portal, u *user, id, sub string) ([]field, form) {
			return []field{{Name: "extendDays", Label: "Extend bidding by (rule days)", Kind: "number", Hint: "0 keeps the closing time."},
				{Name: "reason", Label: "Reason for the amendment", Kind: "textarea", Max: 2000}}, form{"extendDays": "0"}
		},
		Run: runAmend})
	registerAction(&action{Name: "close", Title: "Close bidding", Roles: []string{rolePE},
		Intro:  "Closes the tender and seals the set of bids. The chaincode refuses until the closing time and a short clock-skew grace have passed.",
		Fields: noFields,
		Run: func(p *portal, u *user, id, sub string, in form) (confirmation, []fieldError, error) {
			return p.simple(u, id, "Bidding is closed", "CloseTender", id)
		}})
	registerAction(&action{Name: "finalize-award", Title: "Finalise the award", Roles: []string{rolePE},
		Intro:  "Confirms the award after the standstill period when no complaint is open.",
		Fields: noFields,
		Run: func(p *portal, u *user, id, sub string, in form) (confirmation, []fieldError, error) {
			return p.simple(u, id, "The award is final", "FinalizeAward", id)
		}})
	registerAction(&action{Name: "register-key", Title: "Anchor the opening key", Roles: []string{roleRegistrar},
		Intro:  "Records the hash of the tender's opening public key on the ledger. Bidders and the committee trust only this registered key.",
		Fields: noFields,
		Run:    runRegisterKey})
	registerAction(&action{Name: "debar", Title: "Debar a bidder", Roles: []string{roleRegistrar},
		Fields: func(p *portal, u *user, id, sub string) ([]field, form) {
			return []field{{Name: "bidderID", Label: "Bidder", Kind: "select", Options: []string{"B001", "B002", "B003", "B004", "B005"}, Required: true},
				{Name: "untilDays", Label: "Debarred for (rule days)", Kind: "number", Required: true, Hint: "1 to 365"},
				{Name: "orderRef", Label: "Order reference", Kind: "text", Required: true, Max: 64}}, form{"untilDays": "30"}
		},
		Run: runDebar})
}

func noFields(*portal, *user, string, string) ([]field, form) { return nil, nil }

// simple is an action that is one transaction with the tender ID as its only argument.
func (p *portal) simple(u *user, id, msg, fn string, args ...string) (confirmation, []fieldError, error) {
	t, err := p.tx(u, fn, fn, args...)
	if err != nil {
		return confirmation{}, nil, err
	}
	return confirmation{Action: msg, TenderID: id, Txs: []txRef{t}}, nil, nil
}

func runPublish(p *portal, u *user, _, _ string, in form) (confirmation, []fieldError, error) {
	var errs []fieldError
	bad := func(f, m string) { errs = append(errs, fieldError{f, m}) }
	if in["title"] == "" {
		bad("title", "Enter a title")
	}
	minDays, okMethod := minPeriodDays[in["method"]]
	if !okMethod {
		bad("method", "Choose RFQ, LTM or OTM")
	}
	estimate, ok := parseAmount(in["estimate"])
	if !ok {
		bad("estimate", "Enter the estimate as a whole number of BDT, digits only (for example 1500000)")
	}
	security, ok := parseAmount(in["bidSecurity"])
	if !ok {
		bad("bidSecurity", "Enter the bid security as a whole number of BDT, digits only")
	}
	minBidders, ok := atoiIn(in["minBidders"], 1, 50)
	if !ok {
		bad("minBidders", "Enter a number of bidders from 1 to 50")
	}
	period, ok := atoiIn(in["periodDays"], 1, 365)
	switch {
	case !ok:
		bad("periodDays", "Enter a whole number of days from 1 to 365")
	case okMethod && int64(period) < minDays:
		bad("periodDays", fmt.Sprintf("%s needs at least %d days", in["method"], minDays))
	}
	if len(errs) > 0 {
		return confirmation{}, errs, nil
	}
	now := p.now().Unix()
	id, err := newTenderID(now)
	if err != nil {
		return confirmation{}, nil, err
	}
	// 1. dealer split (custodial, as the neutral registrar): the PE never holds the opening shares
	pub, shares, err := opening.Generate(id, strings.Split(procure.DefaultHolders, ","), thresholdOf)
	if err != nil {
		return confirmation{}, nil, err
	}
	pj, err := opening.CanonicalBytes(pub)
	if err != nil {
		return confirmation{}, nil, err
	}
	keyHash, err := opening.KeyHash(pub)
	if err != nil {
		return confirmation{}, nil, err
	}
	shareDir, err := p.st.path("shares", id)
	if err != nil {
		return confirmation{}, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(shareDir) }
	for _, sh := range shares {
		sj, err := json.MarshalIndent(sh, "", "  ")
		if err == nil {
			err = sealed.WritePrivateFile(shareDir, username(sh.Holder)+".share.json", sj, false)
		}
		if err != nil {
			cleanup()
			return confirmation{}, nil, err
		}
	}
	if err := sealed.WritePrivateFile(shareDir, "public.json", pj, false); err != nil {
		cleanup()
		return confirmation{}, nil, err
	}
	// 2. estimate commitment; the salt stays on this server for the TEC chair
	salt, err := sealed.NewSalt()
	if err != nil {
		cleanup()
		return confirmation{}, nil, err
	}
	commit := sealed.EstimateCommitment(id, estimate, salt)
	edir, err := p.estimateDir()
	if err == nil {
		err = sealed.SaveSecret(edir, sealed.Secret{TenderID: id, BidderID: procure.EstimateKey, Price: estimate, Salt: salt, Commitment: commit}, false)
	}
	if err != nil {
		cleanup()
		return confirmation{}, nil, err
	}
	// 3. tender document
	doc, err := json.Marshal(procure.TenderDocument{Title: in["title"], Method: in["method"], OpeningKey: pub, Attachments: []string{}})
	if err != nil {
		cleanup()
		return confirmation{}, nil, err
	}
	cid, err := p.ipfs.Add(doc)
	if err != nil {
		cleanup()
		return confirmation{}, nil, err
	}
	sum := sha256.Sum256(doc)
	closing := now + int64(period)*p.ts.Day + 30
	openAt := closing + p.ts.Day
	// Meta first: once the transaction may have committed, the tender must stay usable. Only a definite refusal rolls back.
	if err := p.st.writeJSON("tenders/"+id+".json", tenderMeta{DocCID: cid, KeyHash: keyHash, Title: in["title"], Method: in["method"]}); err != nil {
		cleanup()
		return confirmation{}, nil, err
	}
	t, err := p.tx(u, "PublishTender", "PublishTender", id, in["title"], in["method"], hex.EncodeToString(sum[:]), commit,
		strconv.FormatInt(security, 10), strconv.Itoa(minBidders), strconv.FormatInt(closing, 10), strconv.FormatInt(openAt, 10))
	if err != nil {
		if notCommitted(err) { // refused: nothing is on chain; an unknown outcome keeps the shares
			cleanup()
			if mp, e := p.st.path("tenders", id+".json"); e == nil {
				_ = os.Remove(mp)
			}
		}
		return confirmation{}, nil, err
	}
	return confirmation{Action: "Tender published", TenderID: id, Txs: []txRef{t}, Notes: []string{
		"Tender ID: " + id,
		"The opening key was dealt to the five committee holders by the demonstration server.",
		"Next: the BPPA registrar anchors the opening key."}}, nil, nil
}

func runAmend(p *portal, u *user, id, _ string, in form) (confirmation, []fieldError, error) {
	var errs []fieldError
	ext, ok := atoiIn(in["extendDays"], 0, 365)
	if !ok {
		errs = append(errs, fieldError{"extendDays", "Enter a whole number of days from 0 to 365"})
	}
	if in["reason"] == "" {
		errs = append(errs, fieldError{"reason", "Enter the reason for the amendment"})
	}
	if len(errs) > 0 {
		return confirmation{}, errs, nil
	}
	meta, err := p.readMeta(id)
	if err != nil {
		return confirmation{}, nil, &statusError{http.StatusNotFound, "This portal did not publish tender " + id + ", so it cannot amend it."}
	}
	t, ok := p.getTender(u, id)
	if !ok {
		return confirmation{}, nil, &statusError{http.StatusNotFound, "Tender " + id + " could not be read."}
	}
	old, err := p.ipfs.Cat(meta.DocCID)
	if err != nil {
		return confirmation{}, nil, err
	}
	var td procure.TenderDocument
	if err := json.Unmarshal(old, &td); err != nil {
		return confirmation{}, nil, err
	}
	reasonHash := hashText(in["reason"])
	td.Attachments = append(td.Attachments, fmt.Sprintf("amendment-%d: sha256 %s", meta.Amendments+1, reasonHash))
	doc, err := json.Marshal(td)
	if err != nil {
		return confirmation{}, nil, err
	}
	cid, err := p.ipfs.Add(doc)
	if err != nil {
		return confirmation{}, nil, err
	}
	sum := sha256.Sum256(doc)
	tx, err := p.tx(u, "AmendTender", "AmendTender", id, hex.EncodeToString(sum[:]), strconv.FormatInt(t.ClosingAt+int64(ext)*p.ts.Day, 10), reasonHash)
	if err != nil {
		return confirmation{}, nil, err
	}
	meta.DocCID, meta.Amendments = cid, meta.Amendments+1 // only once the chain accepted the amendment
	if err := p.st.writeJSON("tenders/"+id+".json", meta); err != nil {
		return confirmation{}, nil, err
	}
	return confirmation{Action: "Tender amended", TenderID: id, Txs: []txRef{tx}, Notes: []string{"The opening key is unchanged."}}, nil, nil
}

func runRegisterKey(p *portal, u *user, id, _ string, _ form) (confirmation, []fieldError, error) {
	b, err := os.ReadFile(filepath.Join(p.st.root, "shares", id, "public.json")) // #nosec G304 -- id passed validID
	if err != nil {
		return confirmation{}, nil, &statusError{http.StatusConflict, "The opening key of tender " + id + " was not dealt by this server, so it cannot be anchored here."}
	}
	pub, err := opening.ParsePublicKey(b)
	if err != nil {
		return confirmation{}, nil, err
	}
	h, err := opening.KeyHash(pub)
	if err != nil {
		return confirmation{}, nil, err
	}
	t, err := p.tx(u, "RegisterOpeningKey", "RegisterOpeningKey", id, h)
	if err != nil {
		return confirmation{}, nil, err
	}
	return confirmation{Action: "Opening key anchored", TenderID: id, Txs: []txRef{t}, Notes: []string{"Key hash (SHA-256): " + h, "Bidders can now seal their bids."}}, nil, nil
}

func runDebar(p *portal, u *user, _, _ string, in form) (confirmation, []fieldError, error) {
	days, ok := atoiIn(in["untilDays"], 1, 365)
	if !ok {
		return confirmation{}, []fieldError{{"untilDays", "Enter a whole number of days from 1 to 365"}}, nil
	}
	until := p.now().Unix() + int64(days)*p.ts.Day
	t, err := p.tx(u, "DebarBidder", "DebarBidder", in["bidderID"], strconv.FormatInt(until, 10), in["orderRef"])
	if err != nil {
		return confirmation{}, nil, err
	}
	return confirmation{Action: "Bidder " + in["bidderID"] + " is debarred", Txs: []txRef{t}}, nil, nil
}
