package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"
)

type bankReceipt struct{ Ref, TxStatus, ChainRef string }

// bankAPI is the bank oracle as the portal uses it: the oracle, not the portal, records the guarantee on chain as bb/bank1.
type bankAPI interface {
	Guarantee(tender, bidder string, amount, validUntil int64) (bankReceipt, error)
	Performance(tender string, amount int64) (bankReceipt, error)
}

// bankRefusal is the oracle's own refusal ({"error": ...}); its text is shown to the user.
type bankRefusal struct{ Msg string }

func (e *bankRefusal) Error() string { return e.Msg }

// bankClient talks mutual TLS to the bank oracle. The CA file is re-read on every call because the oracle writes a new
// certificate on each run.
type bankClient struct{ url, caFile, certFile, keyFile string }

const bankTimeout = 150 * time.Second // the oracle waits for the commit on every peer

func (b *bankClient) client() (*http.Client, error) {
	ca, err := os.ReadFile(b.caFile) // #nosec G703 G304 -- operator-configured oracle CA path (flag), not request input
	if err != nil {
		return nil, fmt.Errorf("bank oracle CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("bank oracle CA file holds no certificate")
	}
	cert, err := tls.LoadX509KeyPair(b.certFile, b.keyFile)
	if err != nil {
		return nil, fmt.Errorf("portal client certificate: %w", err)
	}
	return &http.Client{Timeout: bankTimeout, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}}}, nil
}

func (b *bankClient) post(path string, body any) (bankReceipt, error) {
	cl, err := b.client()
	if err != nil {
		return bankReceipt{}, err
	}
	raw, _ := json.Marshal(body)
	ctx, cancel := context.WithTimeout(context.Background(), bankTimeout)
	defer cancel()
	// #nosec G704 -- b.url is the operator-configured bank oracle (mTLS-pinned client); path is a code constant
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.url+path, bytes.NewReader(raw))
	if err != nil {
		return bankReceipt{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := cl.Do(req) // #nosec G704 -- request built above from the operator-configured oracle URL
	if err != nil {
		return bankReceipt{}, err // connection trouble: the caller treats it as unavailable
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		var e struct{ Error string }
		if json.Unmarshal(out, &e) != nil || e.Error == "" {
			e.Error = "the bank oracle answered " + resp.Status
		}
		return bankReceipt{}, &bankRefusal{Msg: e.Error}
	}
	var r struct{ Ref, ChainRef, TxStatus string }
	if err := json.Unmarshal(out, &r); err != nil {
		return bankReceipt{}, err
	}
	return bankReceipt{Ref: r.Ref, TxStatus: r.TxStatus, ChainRef: r.ChainRef}, nil
}

func (b *bankClient) Guarantee(tender, bidder string, amount, validUntil int64) (bankReceipt, error) {
	return b.post("/guarantees", map[string]any{"tenderID": tender, "bidderID": bidder, "amount": amount, "validUntil": validUntil})
}

func (b *bankClient) Performance(tender string, amount int64) (bankReceipt, error) {
	return b.post("/performance-securities", map[string]any{"tenderID": tender, "amount": amount})
}

func init() {
	registerAction(&action{Name: "guarantee-approve", Title: "Approve a bid guarantee", Roles: []string{roleBank},
		Intro: "The bank oracle issues a signed guarantee attestation and records it on the ledger.",
		Fields: func(p *portal, u *user, id, sub string) ([]field, form) {
			var r guaranteeRequest
			if p.st.readJSON("requests/"+id+"/"+sub+".json", &r) != nil {
				return nil, nil
			}
			return []field{{Name: "request", Label: "Request", Kind: "info", Hint: fmt.Sprintf("Bidder %s asks for a bid guarantee of %d BDT valid until %s.", r.BidderID, r.Amount, when(r.ValidUntil))}}, nil
		},
		Run: runGuaranteeApprove})
	registerAction(&action{Name: "performance", Title: "Issue the performance security", Roles: []string{roleBank},
		Intro: "The bank oracle issues the performance security of the awarded contract and records it on the ledger.",
		Fields: func(p *portal, u *user, id, sub string) ([]field, form) {
			def := form{}
			if t, ok := p.getTender(u, id); ok && t.WinningPrice > 0 {
				def["amount"] = strconv.FormatInt(t.WinningPrice/10, 10)
			}
			return []field{{Name: "amount", Label: "Amount (BDT)", Kind: "number", Hint: "Default: 10% of the winning price."}}, def
		},
		Run: func(p *portal, u *user, id, sub string, in form) (confirmation, []fieldError, error) {
			amount, ok := parseAmount(in["amount"])
			if !ok {
				return confirmation{}, []fieldError{{"amount", "Enter the amount as a whole number of BDT, digits only"}}, nil
			}
			r, err := p.bank.Performance(id, amount)
			if err != nil {
				return confirmation{}, nil, err
			}
			return confirmation{Action: "Performance security issued", TenderID: id, Notes: bankNotes(r)}, nil, nil
		}})
}

func bankNotes(r bankReceipt) []string {
	return []string{"Bank oracle reference: " + r.Ref, "Chain reference: " + r.ChainRef, "Ledger status: " + r.TxStatus,
		"Recorded on chain by bb/bank1 through the bank oracle; see the audit trail for the transaction ID."}
}

func runGuaranteeApprove(p *portal, u *user, id, bidder string, _ form) (confirmation, []fieldError, error) {
	var r guaranteeRequest
	if err := p.st.readJSON("requests/"+id+"/"+bidder+".json", &r); err != nil {
		return confirmation{}, nil, &statusError{http.StatusConflict, "There is no pending guarantee request from " + bidder + " for tender " + id + "."}
	}
	rc, err := p.bank.Guarantee(id, bidder, r.Amount, r.ValidUntil)
	if err != nil {
		return confirmation{}, nil, err
	}
	_ = p.st.remove("requests", id, bidder+".json")
	return confirmation{Action: "Bid guarantee approved for " + bidder, TenderID: id, Notes: bankNotes(rc)}, nil, nil
}
