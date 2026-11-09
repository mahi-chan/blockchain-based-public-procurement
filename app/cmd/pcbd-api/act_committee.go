package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"pcbd/internal/opening"
	"pcbd/internal/procure"
	"pcbd/internal/sealed"
)

func init() {
	registerAction(&action{Name: "approve-opening", Title: "Approve the opening", Roles: []string{roleTOC},
		Intro:  "Your organisation approves opening the bids. The tender opens once enough organisations have approved after the opening time.",
		Fields: noFields,
		Run: func(p *portal, u *user, id, sub string, in form) (confirmation, []fieldError, error) {
			return p.simple(u, id, "Your approval to open was recorded", "ApproveOpening", id)
		}})
	registerAction(&action{Name: "share", Title: "Provide your opening share", Roles: []string{roleTOC}, Custodial: true,
		Intro:  "Your share of the opening key is applied to every sealed bid. When three shares are in, the demonstration server reveals the simulated competitors' bids; real bidders reveal their own.",
		Fields: noFields, Run: runShare})
	registerAction(&action{Name: "evaluate", Title: "Finalise the evaluation", Roles: []string{roleTEC}, Custodial: true,
		Intro: "Opens the official estimate commitment, excludes non-responsive bidders and fixes the payment schedule. The lowest responsive bid wins.",
		Fields: func(p *portal, u *user, id, sub string) ([]field, form) {
			def := form{}
			if low, ok := p.lowestSecured(u, id); ok {
				def["milestones"] = strconv.FormatInt(low, 10)
			}
			return []field{
				{Name: "milestones", Label: "Payment schedule (BDT, comma-separated)", Kind: "text", Required: true, Hint: "One amount per milestone; together they must equal the winning price. Default: one milestone for the lowest secured price."},
				{Name: "nonResponsive", Label: "Non-responsive bidders (optional)", Kind: "text", Hint: "Bidder IDs separated by commas, for example B004."}}, def
		},
		Run: runEvaluate})
	registerAction(&action{Name: "approve-award", Title: "Approve the award", Roles: []string{roleHOPE},
		Intro: "The head of the procuring entity approves the proposed award; a standstill period for complaints follows.", Fields: noFields,
		Run: func(p *portal, u *user, id, sub string, in form) (confirmation, []fieldError, error) {
			return p.simple(u, id, "The award is approved", "ApproveAward", id)
		}})
	registerAction(&action{Name: "resolve", Title: "Decide a complaint", Roles: []string{rolePanel},
		Fields: func(p *portal, u *user, id, sub string) ([]field, form) {
			grounds, _ := os.ReadFile(filepath.Join(p.st.root, "complaints", id, sub+".txt")) // #nosec G304 -- id and sub passed validID
			text := string(grounds)
			if text == "" {
				text = "(The grounds text is not held by this server; only its hash is on the ledger.)"
			}
			return []field{{Name: "grounds", Label: "Grounds filed by the bidder", Kind: "info", Hint: text},
				{Name: "decision", Label: "Decision", Kind: "select", Options: []string{"UPHELD", "DISMISSED"}, Required: true},
				{Name: "reasons", Label: "Reasons", Kind: "textarea", Max: 2000, Required: true}}, nil
		},
		Run: func(p *portal, u *user, id, cid string, in form) (confirmation, []fieldError, error) {
			t, err := p.tx(u, "ResolveComplaint", "ResolveComplaint", id, cid, in["decision"], hashText(in["reasons"]))
			if err != nil {
				return confirmation{}, nil, err
			}
			return confirmation{Action: "Complaint " + cid + " " + strings.ToLower(in["decision"]), TenderID: id, Txs: []txRef{t}}, nil, nil
		}})
	registerAction(&action{Name: "milestone", Title: "Approve a milestone", Roles: []string{roleEngineer, roleMonitor},
		Intro: "Payment of the milestone is released once the engineer and the civil monitor have both approved, on the same evidence.",
		Fields: func(p *portal, u *user, id, n string) ([]field, form) {
			if ev, ok := p.milestoneEvidence(id, n); ok {
				return []field{{Name: "recorded", Label: "Evidence recorded by the first approver", Kind: "info", Hint: ev}}, nil
			}
			return []field{{Name: "evidence", Label: "Evidence of completion", Kind: "textarea", Max: 2000, Required: true, Hint: "For example: site visit report reference. Only its hash is recorded; the second approver confirms the same evidence."}}, nil
		},
		Run: func(p *portal, u *user, id, n string, in form) (confirmation, []fieldError, error) {
			if _, ok := atoiIn(n, 1, 1000); !ok {
				return confirmation{}, nil, &statusError{http.StatusBadRequest, "That milestone number is not valid."}
			}
			ev, stored := p.milestoneEvidence(id, n)
			if !stored {
				ev = in["evidence"]
			}
			t, err := p.tx(u, "ApproveMilestone", "ApproveMilestone", id, n, hashText(ev))
			if err != nil {
				return confirmation{}, nil, err
			}
			if !stored { // the chaincode demands the same evidence hash from both approvers
				if err := p.st.writeFile("milestones/"+id+"/"+n+".txt", []byte(ev)); err != nil {
					log.Printf("store milestone evidence: %v", err)
				}
			}
			return confirmation{Action: "Milestone " + n + " approved", TenderID: id, Txs: []txRef{t}, Notes: []string{"IBAS pays automatically once both approvals are recorded."}}, nil, nil
		}})
}

func (p *portal) milestoneEvidence(id, n string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(p.st.root, "milestones", id, n+".txt")) // #nosec G304 -- id and n passed validID
	return string(b), err == nil
}

// simulatedIDs are the bidder IDs of the simulated competitors; only their bids are revealed by the portal.
func (p *portal) simulatedIDs() map[string]bool {
	out := map[string]bool{}
	for _, identity := range simulatedBidders {
		if b, err := p.gw.Attribute(identity, "bidderId"); err == nil {
			out[b] = true
		}
	}
	return out
}

func (p *portal) storedPartials(id, bidder string) []opening.Partial {
	var out []opening.Partial
	for _, name := range p.readDirNames("partials", id, bidder) {
		b, err := os.ReadFile(filepath.Join(p.st.root, "partials", id, bidder, name)) // #nosec G304 -- all elements passed validID
		if err != nil {
			continue
		}
		if part, err := opening.ParsePartial(b); err == nil {
			out = append(out, part)
		}
	}
	return out
}

func runShare(p *portal, u *user, id, _ string, _ form) (confirmation, []fieldError, error) {
	ident := u.entry.Identity
	ev := asEval{p.gw, ident}
	if err := procure.RequireOpened(ev, id); err != nil {
		return confirmation{}, nil, userFacing(err)
	}
	raw, err := sealed.ReadPrivateFile(filepath.Join(p.st.root, "shares", id, username(ident)+".share.json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return confirmation{}, nil, &statusError{http.StatusConflict, "This server holds no opening share of yours for tender " + id + "."}
		}
		return confirmation{}, nil, err
	}
	share, err := opening.ParseShare(raw)
	if err != nil {
		return confirmation{}, nil, err
	}
	if share.TenderID != id || share.Holder != ident {
		return confirmation{}, nil, &statusError{http.StatusConflict, "The stored share does not belong to you for this tender."}
	}
	meta, err := p.readMeta(id)
	if err != nil {
		return confirmation{}, nil, &statusError{http.StatusNotFound, "This portal did not publish tender " + id + "."}
	}
	st := infraStore{p.ipfs}
	key, err := procure.TrustedKey(ev, st, id, meta.DocCID, nil)
	if err != nil {
		return confirmation{}, nil, userFacing(err)
	}
	var bids []bidView
	if !p.readAs(u, &bids, "ListBids", id) {
		return confirmation{}, nil, &statusError{http.StatusConflict, "The bids of tender " + id + " cannot be listed for your account."}
	}
	sim := p.simulatedIDs()
	c := confirmation{Action: "Your opening share was applied", TenderID: id}
	sort.Slice(bids, func(i, j int) bool { return bids[i].BidderID < bids[j].BidderID })
	for _, b := range bids {
		if b.Status != "COMMITTED" || !validID(b.BidderID) {
			continue
		}
		cb, pkg, err := procure.FetchPackage(ev, st, id, b.BidderID)
		if err != nil {
			return c, nil, userFacing(err)
		}
		k, err := hex.DecodeString(pkg.K)
		if err != nil {
			return c, nil, fmt.Errorf("package point K is not hex: %w", err)
		}
		part, err := opening.PartialDecrypt(share, k)
		if err != nil {
			return c, nil, err
		}
		if err := p.st.writeJSON("partials/"+id+"/"+b.BidderID+"/"+username(ident)+".json", part); err != nil {
			return c, nil, err
		}
		parts := p.storedPartials(id, b.BidderID)
		if !sim[b.BidderID] {
			c.Notes = append(c.Notes, b.BidderID+": your partial is stored; the bidder reveals their own bid.")
			continue
		}
		if len(parts) < key.Threshold {
			c.Notes = append(c.Notes, fmt.Sprintf("%s: %d of %d shares in; %d more needed.", b.BidderID, len(parts), key.Threshold, key.Threshold-len(parts)))
			continue
		}
		s, _, err := opening.CombineVerified(key, k, parts, func(s []byte) bool { _, e := sealed.DecryptWithS(pkg, s); return e == nil })
		if err != nil {
			return c, nil, &statusError{http.StatusUnprocessableEntity, "The shares for " + b.BidderID + " do not open its bid: " + err.Error()}
		}
		plain, err := sealed.DecryptWithS(pkg, s)
		if err != nil {
			return c, nil, &statusError{http.StatusUnprocessableEntity, "The bid of " + b.BidderID + " cannot be decrypted: " + err.Error()}
		}
		if sealed.BidCommitment(plain.TenderID, plain.BidderID, plain.Price, plain.Salt) != cb.Commitment {
			return c, nil, &statusError{http.StatusUnprocessableEntity, "The decrypted bid of " + b.BidderID + " does not match its on-chain commitment; not revealing."}
		}
		r, err := p.gw.Submit(ident, "RevealBid", id, b.BidderID, strconv.FormatInt(plain.Price, 10), plain.Salt)
		if err != nil {
			return c, nil, err
		}
		c.Txs = append(c.Txs, txRef{"RevealBid " + b.BidderID, r.TxID, r.Block})
		c.Notes = append(c.Notes, b.BidderID+" revealed: "+strings.Trim(strings.TrimSpace(string(r.Payload)), `"`))
	}
	if len(c.Notes) == 0 {
		c.Notes = []string{"There is no sealed bid waiting to be opened."}
	}
	return c, nil, nil
}

// lowestSecured is the lowest revealed price among bids with a verified guarantee, as the chain shows them to u.
func (p *portal) lowestSecured(u *user, id string) (int64, bool) {
	var bids []bidView
	p.readAs(u, &bids, "ListBids", id)
	var low int64
	for _, b := range bids {
		if b.Status == "REVEALED" && b.SecurityVerified && b.Price > 0 && (low == 0 || b.Price < low) {
			low = b.Price
		}
	}
	return low, low > 0
}

func runEvaluate(p *portal, u *user, id, _ string, in form) (confirmation, []fieldError, error) {
	var errs []fieldError
	var amounts []int64
	for _, m := range strings.Split(in["milestones"], ",") {
		v, ok := parseAmount(strings.TrimSpace(m))
		if !ok {
			errs = append(errs, fieldError{"milestones", "Enter each milestone as a whole number of BDT, digits only, separated by commas"})
			break
		}
		amounts = append(amounts, v)
	}
	nonResp := []string{}
	for _, b := range strings.Split(in["nonResponsive"], ",") {
		if b = strings.TrimSpace(b); b != "" {
			if !validID(b) {
				errs = append(errs, fieldError{"nonResponsive", "Bidder IDs may contain only letters, digits, dots, dashes and underscores"})
				break
			}
			nonResp = append(nonResp, b)
		}
	}
	if len(errs) > 0 {
		return confirmation{}, errs, nil
	}
	edir, err := p.estimateDir()
	if err != nil {
		return confirmation{}, nil, err
	}
	if ok, err := sealed.SecretExists(edir, id, procure.EstimateKey); err != nil {
		return confirmation{}, nil, err
	} else if !ok {
		return confirmation{}, nil, &statusError{http.StatusConflict, "The estimate of tender " + id + " is not held by this server."}
	}
	sec, err := sealed.LoadSecret(edir, id, procure.EstimateKey)
	if err != nil {
		return confirmation{}, nil, err
	}
	if sealed.EstimateCommitment(sec.TenderID, sec.Price, sec.Salt) != sec.Commitment {
		return confirmation{}, nil, &statusError{http.StatusConflict, "The stored estimate secret is inconsistent with its commitment; it was not sent."}
	}
	nj, _ := json.Marshal(nonResp)
	sj, _ := json.Marshal(amounts)
	t, err := p.tx(u, "FinalizeEvaluation", "FinalizeEvaluation", id, strconv.FormatInt(sec.Price, 10), sec.Salt, string(nj), string(sj))
	if err != nil {
		return confirmation{}, nil, err
	}
	return confirmation{Action: "Evaluation finalised", TenderID: id, Txs: []txRef{t}, Notes: []string{"The official estimate was opened on the ledger."}}, nil, nil
}
