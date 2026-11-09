package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"

	"google.golang.org/grpc/status"

	"pcbd/internal/fabric"
	"pcbd/internal/procure"
	"pcbd/internal/sealed"
)

const guaranteeValidityDays = 121 // a bid guarantee must outlive the evaluation and standstill periods

// infraError marks a failure of IPFS or another dependency: the user gets the generic "unavailable" page.
type infraError struct{ err error }

func (e *infraError) Error() string { return e.err.Error() }
func (e *infraError) Unwrap() error { return e.err }

// infraStore tags every error of the store as an infrastructure failure.
type infraStore struct{ s store }

func (i infraStore) Add(b []byte) (string, error) {
	c, err := i.s.Add(b)
	if err != nil {
		return "", &infraError{err}
	}
	return c, nil
}

func (i infraStore) Cat(c string) ([]byte, error) {
	b, err := i.s.Cat(c)
	if err != nil {
		return nil, &infraError{err}
	}
	return b, nil
}

// asEval reads through the gateway as one identity (the procure checks only need Evaluate).
type asEval struct {
	gw       gateway
	identity string
}

func (a asEval) Evaluate(fn string, args ...string) ([]byte, error) {
	return a.gw.Evaluate(a.identity, fn, args...)
}

// userFacing turns a refusal by a trust check (its text explains what is wrong) into a 422; outages stay outages.
func userFacing(err error) error {
	var ie *infraError
	if errors.As(err, &ie) {
		return err
	}
	if _, kind := classify(err); kind == errChaincode {
		return err
	}
	if _, ok := status.FromError(err); ok {
		return err
	}
	return &statusError{http.StatusUnprocessableEntity, err.Error()}
}

func errAlreadyBid(tender string) error {
	return &statusError{http.StatusConflict, "You already submitted a bid for " + tender + ". A bid can be submitted only once; use \"Withdraw your bid\" before closing if you need to change it."}
}

// sealAndSubmit seals price under the tender's registered opening key, stores the salt, and submits the commitment as
// identity. The salt is stored before the transaction (a submitted bid without its salt could never be revealed) and an
// existing secret is never overwritten, so a repeated POST cannot create a second bid or lose the first salt.
func (p *portal) sealAndSubmit(identity, tenderID string, price int64) (sealed.Secret, fabric.TxResult, error) {
	var none sealed.Secret
	bidder, err := p.gw.Attribute(identity, "bidderId")
	if err != nil {
		return none, fabric.TxResult{}, &statusError{http.StatusForbidden, "This account is not registered as a bidder."}
	}
	dir, err := p.secretDir(identityDir(identity))
	if err != nil {
		return none, fabric.TxResult{}, err
	}
	if !validID(tenderID) {
		return none, fabric.TxResult{}, &statusError{http.StatusBadRequest, "That tender reference is not valid."}
	}
	if exists, err := sealed.SecretExists(dir, tenderID, bidder); err != nil {
		return none, fabric.TxResult{}, err
	} else if exists {
		return p.resubmitStored(identity, dir, tenderID, bidder)
	}
	meta, err := p.readMeta(tenderID)
	if err != nil {
		return none, fabric.TxResult{}, &statusError{http.StatusNotFound, "This portal did not publish tender " + tenderID + ", so it cannot find its tender document."}
	}
	st := infraStore{p.ipfs}
	key, err := procure.TrustedKey(asEval{p.gw, identity}, st, tenderID, meta.DocCID, nil)
	if err != nil {
		return none, fabric.TxResult{}, userFacing(err)
	}
	salt, err := sealed.NewSalt()
	if err != nil {
		return none, fabric.TxResult{}, err
	}
	pkg, err := sealed.Encrypt(key, sealed.Plain{TenderID: tenderID, BidderID: bidder, Price: price, Salt: salt})
	if err != nil {
		return none, fabric.TxResult{}, err
	}
	pj, err := pkg.Marshal()
	if err != nil {
		return none, fabric.TxResult{}, err
	}
	cid, err := st.Add(pj)
	if err != nil {
		return none, fabric.TxResult{}, err
	}
	sec := sealed.Secret{TenderID: tenderID, BidderID: bidder, Price: price, Salt: salt, PackageCID: cid,
		Commitment: sealed.BidCommitment(tenderID, bidder, price, salt)}
	if err := sealed.SaveSecret(dir, sec, false); err != nil {
		if strings.Contains(err.Error(), "already exists") { // a concurrent POST won
			return none, fabric.TxResult{}, errAlreadyBid(tenderID)
		}
		return none, fabric.TxResult{}, err
	}
	res, err := p.gw.Submit(identity, "SubmitBid", tenderID, sec.Commitment, cid)
	if err != nil {
		if notCommitted(err) {
			_ = os.Remove(secretFile(dir, tenderID, bidder)) // definitely not on chain: allow another try
		} // otherwise the outcome is unknown: the salt stays, and a retry checks the chain first
		return none, fabric.TxResult{}, err
	}
	return sec, res, nil
}

// resubmitStored handles a repeat after a stored salt exists: if the chain already has the bid it is a double submit
// (refused); if not, an earlier attempt ended with an unknown outcome and the stored commitment is submitted again.
func (p *portal) resubmitStored(identity, dir, tenderID, bidder string) (sealed.Secret, fabric.TxResult, error) {
	var none sealed.Secret
	if b, err := p.gw.Evaluate(identity, "GetBid", tenderID, bidder); err == nil && len(b) > 0 {
		var bid bidView
		if json.Unmarshal(b, &bid) == nil && bid.BidderID != "" {
			return none, fabric.TxResult{}, errAlreadyBid(tenderID)
		}
	} else if err != nil {
		if _, kind := classify(err); kind == errUnavailable {
			return none, fabric.TxResult{}, err
		}
	}
	sec, err := sealed.LoadSecret(dir, tenderID, bidder)
	if err != nil {
		return none, fabric.TxResult{}, err
	}
	res, err := p.gw.Submit(identity, "SubmitBid", tenderID, sec.Commitment, sec.PackageCID)
	if err != nil {
		if notCommitted(err) {
			_ = os.Remove(secretFile(dir, tenderID, bidder))
		}
		return none, fabric.TxResult{}, err
	}
	return sec, res, nil
}

func (p *portal) myBidder(u *user) (string, error) {
	b, err := p.gw.Attribute(u.entry.Identity, "bidderId")
	if err != nil {
		return "", &statusError{http.StatusForbidden, "This account is not registered as a bidder."}
	}
	return b, nil
}

func init() {
	registerAction(&action{Name: "bid", Title: "Submit a sealed bid", Roles: []string{roleBidder}, Custodial: true,
		Intro: "Your price is encrypted so that only the opening committee can open it after the closing time. The server keeps your secret salt so you can reveal the bid later.",
		Fields: func(p *portal, u *user, id, sub string) ([]field, form) {
			return []field{{Name: "price", Label: "Your price (BDT)", Kind: "number", Hint: "Whole BDT, digits only, for example 1450000."}}, nil
		},
		Run: func(p *portal, u *user, id, sub string, in form) (confirmation, []fieldError, error) {
			price, ok := parseAmount(in["price"])
			if !ok {
				return confirmation{}, []fieldError{{"price", "Enter your price as a whole number of BDT, digits only (no commas)"}}, nil
			}
			sec, res, err := p.sealAndSubmit(u.entry.Identity, id, price)
			if err != nil {
				return confirmation{}, nil, err
			}
			return confirmation{Action: "Your sealed bid was submitted", TenderID: id, Txs: []txRef{{"SubmitBid", res.TxID, res.Block}},
				Notes: []string{"Commitment: " + sec.Commitment, "Next: ask your bank for the bid guarantee."}}, nil, nil
		}})
	registerAction(&action{Name: "guarantee-request", Title: "Ask your bank for the bid guarantee", Roles: []string{roleBidder},
		Fields: noFields,
		Run: func(p *portal, u *user, id, sub string, in form) (confirmation, []fieldError, error) {
			bidder, err := p.myBidder(u)
			if err != nil {
				return confirmation{}, nil, err
			}
			var bid bidView
			if !p.readAs(u, &bid, "GetBid", id, bidder) || bid.BidderID == "" {
				return confirmation{}, nil, &statusError{http.StatusConflict, "Submit your sealed bid first."}
			}
			t, ok := p.getTender(u, id)
			if !ok {
				return confirmation{}, nil, &statusError{http.StatusNotFound, "Tender " + id + " could not be read."}
			}
			r := guaranteeRequest{TenderID: id, BidderID: bidder, Amount: t.BidSecurityAmount,
				ValidUntil: t.ClosingAt + guaranteeValidityDays*p.ts.Day, RequestedAt: p.now().Unix()}
			if err := p.st.writeJSON("requests/"+id+"/"+bidder+".json", r); err != nil {
				return confirmation{}, nil, err
			}
			return confirmation{Action: "Guarantee requested", TenderID: id, Notes: []string{"Request sent to your bank; the bank officer approves it."}}, nil, nil
		}})
	registerAction(&action{Name: "withdraw", Title: "Withdraw your bid", Roles: []string{roleBidder},
		Intro: "Withdrawing is possible only before the closing time.", Fields: noFields,
		Run: func(p *portal, u *user, id, sub string, in form) (confirmation, []fieldError, error) {
			return p.simple(u, id, "Your bid was withdrawn", "WithdrawBid", id)
		}})
	registerAction(&action{Name: "reveal", Title: "Reveal your bid", Roles: []string{roleBidder}, Custodial: true,
		Intro: "Publishes your price and salt so everyone can check them against your commitment.", Fields: noFields,
		Run: runReveal})
	registerAction(&action{Name: "complaint", Title: "File a complaint", Roles: []string{roleBidder},
		Intro: "A complaint during the standstill period stops the award until the review panel decides.",
		Fields: func(p *portal, u *user, id, sub string) ([]field, form) {
			return []field{{Name: "grounds", Label: "Grounds of the complaint", Kind: "textarea", Max: 2000, Required: true}}, nil
		},
		Run: runComplaint})
	registerAction(&action{Name: "simulate", Title: "Add simulated competing bids", Roles: []string{rolePE},
		Intro:     "Seals and submits bids for three simulated competitors and has the bank simulator record their guarantees. Your own bid still needs your own steps.",
		Custodial: true, Fields: noFields, Run: runSimulate})
}

func runReveal(p *portal, u *user, id, _ string, _ form) (confirmation, []fieldError, error) {
	bidder, err := p.myBidder(u)
	if err != nil {
		return confirmation{}, nil, err
	}
	dir, err := p.secretDir(identityDir(u.entry.Identity))
	if err != nil {
		return confirmation{}, nil, err
	}
	if ok, err := sealed.SecretExists(dir, id, bidder); err != nil {
		return confirmation{}, nil, err
	} else if !ok {
		return confirmation{}, nil, &statusError{http.StatusConflict, "No sealed bid of yours is stored for tender " + id + "."}
	}
	sec, err := sealed.LoadSecret(dir, id, bidder)
	if err != nil {
		return confirmation{}, nil, err
	}
	// a wrong reveal is irreversible (the bid becomes INVALID), so refuse if the stored fields do not reproduce the commitment
	if sealed.BidCommitment(sec.TenderID, sec.BidderID, sec.Price, sec.Salt) != sec.Commitment {
		return confirmation{}, nil, &statusError{http.StatusConflict, "The stored secret does not match your commitment; revealing it would invalidate the bid, so it was not sent."}
	}
	r, err := p.gw.Submit(u.entry.Identity, "RevealBid", id, bidder, strconv.FormatInt(sec.Price, 10), sec.Salt)
	if err != nil {
		return confirmation{}, nil, err
	}
	result := strings.Trim(strings.TrimSpace(string(r.Payload)), `"`)
	return confirmation{Action: "Your bid was revealed: " + result, TenderID: id, Txs: []txRef{{"RevealBid", r.TxID, r.Block}},
		Notes: []string{"Result: " + result}}, nil, nil
}

func runComplaint(p *portal, u *user, id, _ string, in form) (confirmation, []fieldError, error) {
	bidder, err := p.myBidder(u)
	if err != nil {
		return confirmation{}, nil, err
	}
	cid := fmt.Sprintf("C-%s-%d", bidder, p.now().Unix())
	t, err := p.tx(u, "FileComplaint", "FileComplaint", id, cid, hashText(in["grounds"]))
	if err != nil {
		return confirmation{}, nil, err
	}
	if err := p.st.writeFile("complaints/"+id+"/"+cid+".txt", []byte(in["grounds"])); err != nil {
		return confirmation{}, nil, err
	}
	return confirmation{Action: "Complaint filed", TenderID: id, Txs: []txRef{t}, Notes: []string{"Complaint reference: " + cid, "The review panel will decide it."}}, nil, nil
}

// simulatedFactors are the competitors' prices as percent of the official estimate.
var simulatedFactors = []int64{95, 104, 109}

func runSimulate(p *portal, u *user, id, _ string, _ form) (confirmation, []fieldError, error) {
	t, ok := p.getTender(u, id)
	if !ok {
		return confirmation{}, nil, &statusError{http.StatusNotFound, "Tender " + id + " could not be read."}
	}
	if p.now().Unix() >= t.ClosingAt {
		return confirmation{}, []fieldError{{"", "Bidding closed at " + when(t.ClosingAt) + "; simulated bids can no longer be added."}}, nil
	}
	edir, err := p.estimateDir()
	if err != nil {
		return confirmation{}, nil, err
	}
	est, err := sealed.LoadSecret(edir, id, procure.EstimateKey)
	if err != nil {
		return confirmation{}, nil, &statusError{http.StatusConflict, "The estimate of tender " + id + " is not held by this server, so competitors cannot be simulated."}
	}
	c := confirmation{Action: "Simulated competing bids added", TenderID: id}
	for i, identity := range simulatedBidders {
		bidder, err := p.gw.Attribute(identity, "bidderId")
		if err != nil {
			return confirmation{}, nil, err
		}
		dir, err := p.secretDir(identityDir(identity))
		if err != nil {
			return confirmation{}, nil, err
		}
		if exists, err := sealed.SecretExists(dir, id, bidder); err != nil {
			return confirmation{}, nil, err
		} else if exists {
			c.Notes = append(c.Notes, bidder+" already has a bid.")
			continue
		}
		_, res, err := p.sealAndSubmit(identity, id, est.Price*simulatedFactors[i]/100)
		if err != nil {
			return confirmation{}, nil, err
		}
		c.Txs = append(c.Txs, txRef{"SubmitBid " + bidder, res.TxID, res.Block})
		rc, err := p.bank.Guarantee(id, bidder, t.BidSecurityAmount, t.ClosingAt+guaranteeValidityDays*p.ts.Day)
		if err != nil {
			return confirmation{}, nil, err
		}
		c.Notes = append(c.Notes, "Guarantee for "+bidder+": "+rc.Ref)
	}
	return c, nil, nil
}
