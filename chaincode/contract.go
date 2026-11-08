package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/hyperledger/fabric-chaincode-go/v2/pkg/statebased"
	"github.com/hyperledger/fabric-chaincode-go/v2/shim"
	"github.com/hyperledger/fabric-contract-api-go/v2/contractapi"
	"github.com/hyperledger/fabric-protos-go-apiv2/common"
	"github.com/hyperledger/fabric-protos-go-apiv2/msp"
	"google.golang.org/protobuf/proto"
)

// ProcureContract implements the ProcureChain-BD smart contract. See model.go for the
// determinism rules that every function in this file obeys.
type ProcureContract struct {
	contractapi.Contract
}

// Composite-key object types (also written as docType in the JSON values).
const (
	objTender    = "TENDER"
	objBidder    = "BIDDER"
	objBid       = "BID"
	objSeal      = "SEAL"
	objComplaint = "COMPLAINT"
	objAward     = "AWARD"
	objOpenKey   = "OPENINGKEY"
	objFlag      = "FLAG"
	objMilestone = "MILESTONE"
)

var hex64 = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ---------------------------------------------------------------------------
// generic helpers

type ctxI = contractapi.TransactionContextInterface

// now returns the transaction timestamp (unix seconds): the ONLY clock used.
func now(ctx ctxI) (int64, error) {
	ts, err := ctx.GetStub().GetTxTimestamp()
	if err != nil {
		return 0, fmt.Errorf("cannot read tx timestamp: %w", err)
	}
	return ts.GetSeconds(), nil
}

func emit(ctx ctxI, name string, payload any) error {
	b, err := json.Marshal(payload) // struct/map keys are emitted in a deterministic order
	if err != nil {
		return err
	}
	return ctx.GetStub().SetEvent(name, b)
}

func ckey(stub shim.ChaincodeStubInterface, obj string, attrs ...string) (string, error) {
	return stub.CreateCompositeKey(obj, attrs)
}

func getObj(stub shim.ChaincodeStubInterface, out any, obj string, attrs ...string) (bool, error) {
	k, err := ckey(stub, obj, attrs...)
	if err != nil {
		return false, err
	}
	raw, err := stub.GetState(k)
	if err != nil {
		return false, err
	}
	if raw == nil {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}

func putObj(stub shim.ChaincodeStubInterface, v any, obj string, attrs ...string) error {
	k, err := ckey(stub, obj, attrs...)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return stub.PutState(k, raw)
}

// scan calls fn(value) for every state entry under the partial composite key, in key order.
func scan(stub shim.ChaincodeStubInterface, obj string, attrs []string, fn func(raw []byte) error) error {
	it, err := stub.GetStateByPartialCompositeKey(obj, attrs)
	if err != nil {
		return err
	}
	defer it.Close()
	for it.HasNext() {
		kv, err := it.Next()
		if err != nil {
			return err
		}
		if err := fn(kv.Value); err != nil {
			return err
		}
	}
	return nil
}

func validID(name, s string) error {
	if s == "" || len(s) > 128 || !utf8.ValidString(s) {
		return fmt.Errorf("%s must be 1-128 valid UTF-8 characters", name)
	}
	if strings.Contains(s, "|") {
		return fmt.Errorf("%s must not contain '|'", name)
	}
	for _, r := range s {
		if r < 0x20 || r == 0x10FFFF {
			return fmt.Errorf("%s contains a control character", name)
		}
	}
	return nil
}

func checkHex64(name, s string) error {
	if !hex64.MatchString(s) {
		return fmt.Errorf("%s must be 64 lowercase hex characters", name)
	}
	return nil
}

func checkAmount(name string, v int64) error {
	if v <= 0 || v > MaxAmount {
		return fmt.Errorf("%s must be in (0, %d]", name, MaxAmount)
	}
	return nil
}

func sortedUnique(in []string) []string {
	m := append([]string(nil), in...)
	sort.Strings(m)
	out := []string{}
	for i, s := range m {
		if i == 0 || s != m[i-1] {
			out = append(out, s)
		}
	}
	return out
}

func inList(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// identity

type actor struct {
	ID, MSP, Role, BidderID string
}

func getActor(ctx ctxI) (*actor, error) {
	ci := ctx.GetClientIdentity()
	id, err := ci.GetID()
	if err != nil {
		return nil, fmt.Errorf("cannot read caller ID: %w", err)
	}
	msp, err := ci.GetMSPID()
	if err != nil {
		return nil, fmt.Errorf("cannot read caller MSP: %w", err)
	}
	role, _, err := ci.GetAttributeValue(AttrRole)
	if err != nil {
		return nil, fmt.Errorf("cannot read role attribute: %w", err)
	}
	bid, _, err := ci.GetAttributeValue(AttrBidderID)
	if err != nil {
		return nil, fmt.Errorf("cannot read bidderId attribute: %w", err)
	}
	return &actor{ID: id, MSP: msp, Role: role, BidderID: bid}, nil
}

// requireRole checks the caller's role attribute and, when msp != "", the caller's MSP.
func requireRole(ctx ctxI, role, msp string) (*actor, error) {
	a, err := getActor(ctx)
	if err != nil {
		return nil, err
	}
	if a.Role != role {
		return nil, fmt.Errorf("caller role %q is not allowed, role %s required", a.Role, role)
	}
	if msp != "" && a.MSP != msp {
		return nil, fmt.Errorf("caller MSP %q is not allowed, MSP %s required", a.MSP, msp)
	}
	return a, nil
}

// requireTOCMember: TOC members are the PE's own 3 members plus one BPPA and one CAG member.
func requireTOCMember(ctx ctxI, t *Tender) (*actor, error) {
	a, err := requireRole(ctx, RoleTOCMember, "")
	if err != nil {
		return nil, err
	}
	if a.MSP != t.PEMSP && a.MSP != MSPBPPA && a.MSP != MSPCAG {
		return nil, fmt.Errorf("caller MSP %q is not a TOC org for tender %s (%s, %s or %s)", a.MSP, t.TenderID, t.PEMSP, MSPBPPA, MSPCAG)
	}
	return a, nil
}

// requireBidder returns the caller's bidderId (role BIDDER with a bidderId attribute).
func requireBidder(ctx ctxI) (*actor, error) {
	// bidders are enrolled by BPPA's CA
	a, err := requireRole(ctx, RoleBidder, MSPBPPA)
	if err != nil {
		return nil, err
	}
	if a.BidderID == "" {
		return nil, fmt.Errorf("BIDDER certificate has no bidderId attribute")
	}
	return a, nil
}

// ---------------------------------------------------------------------------
// state loaders

// loadTender returns the merged tender view: the TENDER record plus the AWARD record, with the
// status taken from AWARD once it has one and UNDER_REVIEW / OpenComplaints derived from the
// OPEN COMPLAINT keys while the award is proposed. The JSON shape equals the pre-split Tender.
func loadTender(stub shim.ChaincodeStubInterface, id string) (*Tender, error) {
	var t Tender
	ok, err := getObj(stub, &t, objTender, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("tender %s not found", id)
	}
	a, err := loadAward(stub, id)
	if err != nil {
		return nil, err
	}
	ownStatus := t.Status
	t.Cycle = a.Cycle
	t.OfficialEstimate, t.NonResponsive = a.OfficialEstimate, a.NonResponsive
	t.WinnerBidderID, t.WinningPrice, t.StandstillEndsAt = a.WinnerBidderID, a.WinningPrice, a.StandstillEndsAt
	t.AwardedAt, t.ContractedAt, t.PerformanceSecRef = a.AwardedAt, a.ContractedAt, a.PerformanceSecRef
	if a.Status != "" {
		t.Status = a.Status
	}
	if a.Status == StAwardProposed {
		cps, err := listComplaints(stub, id)
		if err != nil {
			return nil, err
		}
		for _, c := range cps {
			switch {
			case c.Status == CpUpheld && c.Cycle == a.Cycle:
				// An upheld complaint of the current round reverts the award without any AWARD write
				// (so the PE's peer has no veto): the tender is back at its TENDER status until the
				// next FinalizeEvaluation starts a new round.
				t.Status, t.OpenComplaints = ownStatus, 0
				t.WinnerBidderID, t.WinningPrice, t.StandstillEndsAt = "", 0, 0
				t.NonResponsive = []string{}
				return &t, nil
			case c.Status == CpOpen:
				t.OpenComplaints++
			}
		}
		if t.OpenComplaints > 0 {
			t.Status = StUnderReview
		}
	}
	return &t, nil
}

// loadAward returns the AWARD record, created by PublishTender; a missing one is an error.
func loadAward(stub shim.ChaincodeStubInterface, id string) (*Award, error) {
	var a Award
	ok, err := getObj(stub, &a, objAward, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("award record of tender %s not found", id)
	}
	if a.NonResponsive == nil {
		a.NonResponsive = []string{}
	}
	return &a, nil
}

func saveAward(stub shim.ChaincodeStubInterface, a *Award) error {
	a.DocType = objAward
	if a.NonResponsive == nil {
		a.NonResponsive = []string{}
	}
	return putObj(stub, a, objAward, a.TenderID)
}

// setKeyPolicy sets a serialized key-level endorsement policy on a composite key.
func setKeyPolicy(stub shim.ChaincodeStubInterface, pol []byte, objType string, keyParts ...string) error {
	k, err := ckey(stub, objType, keyParts...)
	if err != nil {
		return err
	}
	return stub.SetStateValidationParameter(k, pol)
}

// setOrgsPolicy sets a key-level policy requiring a peer of every listed org to endorse.
func setOrgsPolicy(stub shim.ChaincodeStubInterface, objType string, keyParts []string, mspIDs ...string) error {
	ep, err := statebased.NewStateEP(nil)
	if err != nil {
		return err
	}
	if err := ep.AddOrgs(statebased.RoleTypePeer, mspIDs...); err != nil {
		return err
	}
	pol, err := ep.Policy()
	if err != nil {
		return err
	}
	return setKeyPolicy(stub, pol, objType, keyParts...)
}

func signedBy(i int32) *common.SignaturePolicy {
	return &common.SignaturePolicy{Type: &common.SignaturePolicy_SignedBy{SignedBy: i}}
}

func nOutOf(n int32, rules ...*common.SignaturePolicy) *common.SignaturePolicy {
	return &common.SignaturePolicy{Type: &common.SignaturePolicy_NOutOf_{NOutOf: &common.SignaturePolicy_NOutOf{N: n, Rules: rules}}}
}

// setAwardPolicy sets the AWARD key-level policy PE AND BPPA AND (CAG OR ACC), all as peers.
// statebased can only AND orgs, so the SignaturePolicyEnvelope is assembled directly.
func setAwardPolicy(stub shim.ChaincodeStubInterface, peMSP, tenderID string) error {
	var ids []*msp.MSPPrincipal
	for _, id := range []string{peMSP, MSPBPPA, MSPCAG, MSPACC} {
		role, err := proto.Marshal(&msp.MSPRole{Role: msp.MSPRole_PEER, MspIdentifier: id})
		if err != nil {
			return err
		}
		ids = append(ids, &msp.MSPPrincipal{PrincipalClassification: msp.MSPPrincipal_ROLE, Principal: role})
	}
	pol, err := proto.Marshal(&common.SignaturePolicyEnvelope{
		Rule:       nOutOf(3, signedBy(0), signedBy(1), nOutOf(1, signedBy(2), signedBy(3))),
		Identities: ids,
	})
	if err != nil {
		return err
	}
	return setKeyPolicy(stub, pol, objAward, tenderID)
}

// saveTender stores the pre-award part of the tender; award-stage fields live under the AWARD key.
func saveTender(stub shim.ChaincodeStubInterface, t *Tender) error {
	rec := *t
	rec.DocType = objTender
	rec.OfficialEstimate, rec.NonResponsive = 0, []string{}
	rec.WinnerBidderID, rec.WinningPrice, rec.StandstillEndsAt, rec.OpenComplaints = "", 0, 0, 0
	rec.AwardedAt, rec.ContractedAt, rec.PerformanceSecRef = 0, 0, ""
	return putObj(stub, rec, objTender, rec.TenderID)
}

func loadBid(stub shim.ChaincodeStubInterface, tid, bidder string) (*Bid, error) {
	var b Bid
	ok, err := getObj(stub, &b, objBid, tid, bidder)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("bid of %s on tender %s not found", bidder, tid)
	}
	return &b, nil
}

func saveBid(stub shim.ChaincodeStubInterface, b *Bid) error {
	b.DocType = objBid
	return putObj(stub, b, objBid, b.TenderID, b.BidderID)
}

// errNotRegistered is returned by loadBidder when no such bidder exists.
var errNotRegistered = errors.New("bidder is not registered")

func loadBidder(stub shim.ChaincodeStubInterface, id string) (*Bidder, error) {
	var b Bidder
	ok, err := getObj(stub, &b, objBidder, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%w (%s)", errNotRegistered, id)
	}
	return &b, nil
}

func requireStatus(t *Tender, want string) error {
	if t.Status != want {
		return fmt.Errorf("tender %s is %s, %s required", t.TenderID, t.Status, want)
	}
	return nil
}

func debarredAt(b *Bidder, ts int64) bool {
	return b.Status == BrDebarred && b.DebarredUntil > ts
}

func listBids(stub shim.ChaincodeStubInterface, tid string) ([]Bid, error) {
	out := []Bid{}
	err := scan(stub, objBid, []string{tid}, func(raw []byte) error {
		var b Bid
		if err := json.Unmarshal(raw, &b); err != nil {
			return err
		}
		out = append(out, b)
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].BidderID < out[j].BidderID })
	return out, err
}

func listComplaints(stub shim.ChaincodeStubInterface, tid string) ([]Complaint, error) {
	out := []Complaint{}
	err := scan(stub, objComplaint, []string{tid}, func(raw []byte) error {
		var c Complaint
		if err := json.Unmarshal(raw, &c); err != nil {
			return err
		}
		out = append(out, c)
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].ComplaintID < out[j].ComplaintID })
	return out, err
}

// raiseFlag writes (or overwrites) a flag. Flags are keyed by (tender, code, subject).
func raiseFlag(stub shim.ChaincodeStubInterface, tid, code, subject, detail string, ts int64) error {
	f := Flag{DocType: objFlag, TenderID: tid, Code: code, Subject: subject, Detail: detail, RaisedAt: ts}
	return putObj(stub, f, objFlag, tid, code, subject)
}

// raiseRoundFlag raises a flag whose detail names the evaluation round. Flags are keyed without the
// round, so a re-evaluation overwrites the previous round's flag; the detail keeps the round visible.
func raiseRoundFlag(stub shim.ChaincodeStubInterface, cycle int, tid, code, subject, detail string, ts int64) error {
	return raiseFlag(stub, tid, code, subject, fmt.Sprintf("round %d: %s", cycle, detail), ts)
}

// ---------------------------------------------------------------------------
// R0, R17: bidder registry

// RegisterBidder (R0) registers a new ACTIVE bidder. Caller: REGISTRAR at BPPAMSP.
func (c *ProcureContract) RegisterBidder(ctx contractapi.TransactionContextInterface, bidderID, regNoHash, certFingerprint string) error {
	if _, err := requireRole(ctx, RoleRegistrar, MSPBPPA); err != nil {
		return err
	}
	if err := validID("bidderID", bidderID); err != nil {
		return err
	}
	if err := checkHex64("regNoHash", regNoHash); err != nil {
		return err
	}
	if certFingerprint == "" || len(certFingerprint) > 256 {
		return fmt.Errorf("certFingerprint must be 1-256 characters")
	}
	stub := ctx.GetStub()
	var existing Bidder
	if ok, err := getObj(stub, &existing, objBidder, bidderID); err != nil {
		return err
	} else if ok {
		return fmt.Errorf("bidder %s already registered", bidderID)
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	b := Bidder{DocType: objBidder, BidderID: bidderID, RegNoHash: regNoHash, CertFingerprint: certFingerprint, Status: BrActive, RegisteredAt: ts}
	if err := putObj(stub, b, objBidder, bidderID); err != nil {
		return err
	}
	return emit(ctx, EvtBidderRegistered, map[string]any{"bidderID": bidderID})
}

// DebarBidder (R17) debars a bidder until the given time. Caller: REGISTRAR at BPPAMSP.
func (c *ProcureContract) DebarBidder(ctx contractapi.TransactionContextInterface, bidderID string, until int64, orderRef string) error {
	if _, err := requireRole(ctx, RoleRegistrar, MSPBPPA); err != nil {
		return err
	}
	if orderRef == "" {
		return fmt.Errorf("orderRef is required")
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	if until <= ts {
		return fmt.Errorf("until must be in the future")
	}
	stub := ctx.GetStub()
	b, err := loadBidder(stub, bidderID)
	if err != nil {
		return err
	}
	if debarredAt(b, ts) && until <= b.DebarredUntil {
		return fmt.Errorf("until must be later than the current debarment end %d", b.DebarredUntil)
	}
	b.Status, b.DebarredUntil, b.DebarOrderRef = BrDebarred, until, orderRef
	if err := putObj(stub, b, objBidder, bidderID); err != nil {
		return err
	}
	return emit(ctx, EvtBidderDebarred, map[string]any{"bidderID": bidderID, "until": until, "orderRef": orderRef})
}

// ---------------------------------------------------------------------------
// R1, R2: publication

// PublishTender (R1) publishes a tender. Caller: PE_OFFICIAL; PEMSP is the caller's MSP.
// A key-level endorsement policy requires peers of PEMSP AND BPPAMSP to endorse changes
// to the tender record.
func (c *ProcureContract) PublishTender(ctx contractapi.TransactionContextInterface, tenderID, title, method, docHash, estimateCommitment string, bidSecurityAmount int64, minBidders int, closingAt, openingAt int64) error {
	a, err := requireRole(ctx, RolePEOfficial, "")
	if err != nil {
		return err
	}
	if err := validID("tenderID", tenderID); err != nil {
		return err
	}
	if title == "" {
		return fmt.Errorf("title is required")
	}
	period, ok := MinTenderPeriod[method]
	if !ok {
		return fmt.Errorf("unknown procurement method %q (OTM, LTM or RFQ)", method)
	}
	if err := checkHex64("docHash", docHash); err != nil {
		return err
	}
	if err := checkHex64("estimateCommitment", estimateCommitment); err != nil {
		return err
	}
	if bidSecurityAmount < 0 || bidSecurityAmount > MaxAmount {
		return fmt.Errorf("bidSecurityAmount out of range")
	}
	if minBidders < 1 {
		return fmt.Errorf("minBidders must be at least 1")
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	if closingAt-ts < period {
		return fmt.Errorf("tender period too short for %s: closingAt must be at least %d seconds after now", method, period)
	}
	if openingAt < closingAt {
		return fmt.Errorf("openingAt must not be before closingAt")
	}
	if a.MSP == MSPBPPA || a.MSP == MSPCAG || a.MSP == MSPACC {
		// The award policy needs the PE as an org distinct from the oversight bodies, or its principals collapse.
		return fmt.Errorf("MSP %s is an oversight body and cannot be a procuring entity", a.MSP)
	}
	stub := ctx.GetStub()
	var existing Tender
	if found, err := getObj(stub, &existing, objTender, tenderID); err != nil {
		return err
	} else if found {
		return fmt.Errorf("tender %s already exists", tenderID)
	}
	t := &Tender{
		TenderID: tenderID, PEMSP: a.MSP, Title: title, Method: method, DocHash: docHash,
		EstimateCommitment: estimateCommitment, BidSecurityAmount: bidSecurityAmount, MinBidders: minBidders,
		PublishedAt: ts, ClosingAt: closingAt, OpeningAt: openingAt, Status: StPublished, Version: 1,
		Amendments: []Amendment{}, OpeningApprovals: []string{}, NonResponsive: []string{},
	}
	if err := saveTender(stub, t); err != nil {
		return err
	}
	// TENDER key-level policy: the PE's peers and the regulator's (BPPA) peers must both endorse.
	if err := setOrgsPolicy(stub, objTender, []string{tenderID}, a.MSP, MSPBPPA); err != nil {
		return err
	}
	// AWARD key (report 5.4): created now so that its strict policy exists before any award step.
	if err := saveAward(stub, &Award{TenderID: tenderID}); err != nil {
		return err
	}
	if err := setAwardPolicy(stub, a.MSP, tenderID); err != nil {
		return err
	}
	return emit(ctx, EvtTenderPublished, map[string]any{"tenderID": tenderID, "peMSP": a.MSP, "closingAt": closingAt, "openingAt": openingAt, "docHash": docHash})
}

// AmendTender (R2) amends a published tender. Caller: PE_OFFICIAL of the tender's PEMSP.
// An amendment within LateAmendmentWindow of the deadline must extend the deadline by at
// least MinExtensionAfterLateAmendment and raises LATE_AMENDMENT.
func (c *ProcureContract) AmendTender(ctx contractapi.TransactionContextInterface, tenderID, newDocHash string, newClosingAt int64, reasonHash string) error {
	stub := ctx.GetStub()
	t, err := loadTender(stub, tenderID)
	if err != nil {
		return err
	}
	if _, err := requireRole(ctx, RolePEOfficial, t.PEMSP); err != nil {
		return err
	}
	if err := requireStatus(t, StPublished); err != nil {
		return err
	}
	if err := checkHex64("newDocHash", newDocHash); err != nil {
		return err
	}
	if err := checkHex64("reasonHash", reasonHash); err != nil {
		return err
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	if ts >= t.ClosingAt {
		return fmt.Errorf("tender already past closingAt")
	}
	if newClosingAt < t.ClosingAt {
		return fmt.Errorf("newClosingAt must not be earlier than the current closingAt")
	}
	late := t.ClosingAt-ts < LateAmendmentWindow
	if late && newClosingAt < ts+MinExtensionAfterLateAmendment {
		return fmt.Errorf("late amendment requires an extension: newClosingAt must be at least %d seconds after now", MinExtensionAfterLateAmendment)
	}
	delta := newClosingAt - t.ClosingAt
	t.ClosingAt = newClosingAt
	t.OpeningAt += delta
	t.DocHash = newDocHash
	t.Version++
	t.Amendments = append(t.Amendments, Amendment{Version: t.Version, DocHash: newDocHash, ReasonHash: reasonHash, NewClosingAt: newClosingAt, At: ts})
	if err := saveTender(stub, t); err != nil {
		return err
	}
	if delta > 0 {
		// a moved deadline raises the required guarantee validity: re-verification needed
		bids, err := listBids(stub, tenderID)
		if err != nil {
			return err
		}
		for i := range bids {
			b := &bids[i]
			if b.SecurityVerified && b.SecurityValidUntil < newClosingAt+BidSecurityMinValidity {
				b.SecurityVerified = false
				if err := saveBid(stub, b); err != nil {
					return err
				}
			}
		}
	}
	if late {
		if err := raiseFlag(stub, tenderID, FlagLateAmendment, tenderID, "amended "+strconv.FormatInt(t.ClosingAt-delta-ts, 10)+"s before the original closing time", ts); err != nil {
			return err
		}
	}
	return emit(ctx, EvtTenderAmended, map[string]any{"tenderID": tenderID, "version": t.Version, "closingAt": t.ClosingAt, "openingAt": t.OpeningAt, "late": late})
}

// ---------------------------------------------------------------------------
// R3-R5: bids

// SubmitBid (R3) creates or replaces the caller's sealed bid. Caller: BIDDER.
func (c *ProcureContract) SubmitBid(ctx contractapi.TransactionContextInterface, tenderID, commitment, packageCID string) error {
	a, err := requireBidder(ctx)
	if err != nil {
		return err
	}
	if err := validID("bidderId", a.BidderID); err != nil {
		return err
	}
	if err := checkHex64("commitment", commitment); err != nil {
		return err
	}
	if packageCID == "" || len(packageCID) > 256 {
		return fmt.Errorf("packageCID must be 1-256 characters")
	}
	stub := ctx.GetStub()
	bidder, err := loadBidder(stub, a.BidderID)
	if err != nil {
		return err
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	if debarredAt(bidder, ts) {
		return fmt.Errorf("bidder %s is debarred until %d", a.BidderID, bidder.DebarredUntil)
	}
	t, err := loadTender(stub, tenderID)
	if err != nil {
		return err
	}
	if err := requireStatus(t, StPublished); err != nil {
		return err
	}
	if ts >= t.ClosingAt {
		return fmt.Errorf("tender is closed for bids (closingAt reached)")
	}
	var ok OpeningKey
	if found, err := getObj(stub, &ok, objOpenKey, tenderID); err != nil {
		return err
	} else if !found {
		return fmt.Errorf("no opening key is registered for tender %s: bids cannot be sealed to an unregistered key", tenderID)
	}
	b := Bid{TenderID: tenderID, BidderID: a.BidderID}
	if found, err := getObj(stub, &b, objBid, tenderID, a.BidderID); err != nil {
		return err
	} else if found && b.Status != BsCommitted {
		// a WITHDRAWN bid starts afresh (its security record is not carried over)
		b = Bid{TenderID: tenderID, BidderID: a.BidderID}
	}
	// replacement of a COMMITTED bid keeps SecurityVerified and the security fields
	b.Commitment, b.PackageCID, b.Status, b.SubmittedAt = commitment, packageCID, BsCommitted, ts
	b.Price, b.RevealedAt = 0, 0
	if err := saveBid(stub, &b); err != nil {
		return err
	}
	return emit(ctx, EvtBidCommitted, map[string]any{"tenderID": tenderID, "bidderID": a.BidderID, "commitment": commitment})
}

// RegisterOpeningKey (R1b) anchors the SHA-256 of the tender's opening public key on the ledger.
// Caller: REGISTRAR at BPPAMSP (the dealer organisation, not the procuring entity). The tender must be
// PUBLISHED, and the registration is write-once: AmendTender cannot change it and the key-level policy
// (BPPAMSP AND CAGMSP) keeps the PE from rewriting it. Bidders and the opening committee compare the key
// in the tender document against this hash, so a PE cannot substitute a key it generated itself.
func (c *ProcureContract) RegisterOpeningKey(ctx contractapi.TransactionContextInterface, tenderID, pubKeySHA256 string) error {
	a, err := requireRole(ctx, RoleRegistrar, MSPBPPA)
	if err != nil {
		return err
	}
	if err := checkHex64("pubKeySHA256", pubKeySHA256); err != nil {
		return err
	}
	stub := ctx.GetStub()
	t, err := loadTender(stub, tenderID)
	if err != nil {
		return err
	}
	if err := requireStatus(t, StPublished); err != nil {
		return err
	}
	var existing OpeningKey
	if found, err := getObj(stub, &existing, objOpenKey, tenderID); err != nil {
		return err
	} else if found {
		return fmt.Errorf("opening key of tender %s is already registered and cannot be changed", tenderID)
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	k := OpeningKey{DocType: objOpenKey, TenderID: tenderID, SHA256: pubKeySHA256, RegisteredBy: a.ID, RegisteredAt: ts}
	if err := putObj(stub, k, objOpenKey, tenderID); err != nil {
		return err
	}
	if err := setOrgsPolicy(stub, objOpenKey, []string{tenderID}, MSPBPPA, MSPCAG); err != nil {
		return err
	}
	return emit(ctx, EvtOpeningKeyRegistered, map[string]any{"tenderID": tenderID, "sha256": pubKeySHA256})
}

// GetOpeningKey returns the registered opening key hash of a tender.
func (c *ProcureContract) GetOpeningKey(ctx contractapi.TransactionContextInterface, tenderID string) (*OpeningKey, error) {
	var k OpeningKey
	ok, err := getObj(ctx.GetStub(), &k, objOpenKey, tenderID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("no opening key registered for tender %s", tenderID)
	}
	return &k, nil
}

// RecordBidSecurity (R4) records a verified bid guarantee. Caller: ORACLE_BANK at BankOracleMSP.
// The bank's signature is trusted via its MSP identity; no guarantee document is verified on-chain.
func (c *ProcureContract) RecordBidSecurity(ctx contractapi.TransactionContextInterface, tenderID, bidderID, guaranteeRef string, amount, validUntil int64) error {
	if _, err := requireRole(ctx, RoleOracleBank, MSPBank); err != nil {
		return err
	}
	if guaranteeRef == "" {
		return fmt.Errorf("guaranteeRef is required")
	}
	stub := ctx.GetStub()
	t, err := loadTender(stub, tenderID)
	if err != nil {
		return err
	}
	b, err := loadBid(stub, tenderID, bidderID)
	if err != nil {
		return err
	}
	if b.Status != BsCommitted {
		return fmt.Errorf("bid is %s, COMMITTED required", b.Status)
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	if ts >= t.OpeningAt {
		return fmt.Errorf("bid security can only be recorded before openingAt")
	}
	if amount < t.BidSecurityAmount {
		return fmt.Errorf("amount %d is below the required bid security %d", amount, t.BidSecurityAmount)
	}
	if validUntil < t.ClosingAt+BidSecurityMinValidity {
		return fmt.Errorf("validUntil must be at least %d seconds after closingAt", BidSecurityMinValidity)
	}
	b.SecurityVerified, b.SecurityRef, b.SecurityAmount, b.SecurityValidUntil = true, guaranteeRef, amount, validUntil
	if err := saveBid(stub, b); err != nil {
		return err
	}
	return emit(ctx, EvtBidSecurityRecorded, map[string]any{"tenderID": tenderID, "bidderID": bidderID, "guaranteeRef": guaranteeRef})
}

// WithdrawBid (R5) withdraws the caller's bid before closing. Caller: the bidder.
func (c *ProcureContract) WithdrawBid(ctx contractapi.TransactionContextInterface, tenderID string) error {
	a, err := requireBidder(ctx)
	if err != nil {
		return err
	}
	stub := ctx.GetStub()
	t, err := loadTender(stub, tenderID)
	if err != nil {
		return err
	}
	b, err := loadBid(stub, tenderID, a.BidderID)
	if err != nil {
		return err
	}
	if b.Status != BsCommitted {
		return fmt.Errorf("bid is %s, COMMITTED required", b.Status)
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	if t.Status != StPublished || ts >= t.ClosingAt {
		return fmt.Errorf("tender is closed; bids can no longer be withdrawn")
	}
	b.Status = BsWithdrawn
	if err := saveBid(stub, b); err != nil {
		return err
	}
	return emit(ctx, EvtBidWithdrawn, map[string]any{"tenderID": tenderID, "bidderID": a.BidderID})
}

// ---------------------------------------------------------------------------
// R6-R8: closing, opening, reveal

// CloseTender (R6) seals the set of bid commitments. Caller: anyone, once closingAt has passed.
// Zero bids fail the tender; one bid / fewer than MinBidders raise flags and the tender is
// still CLOSED (flags are transparency signals, not vetoes).
func (c *ProcureContract) CloseTender(ctx contractapi.TransactionContextInterface, tenderID string) error {
	stub := ctx.GetStub()
	t, err := loadTender(stub, tenderID)
	if err != nil {
		return err
	}
	if err := requireStatus(t, StPublished); err != nil {
		return err
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	if ts < t.ClosingAt {
		return fmt.Errorf("closingAt not reached yet")
	}
	bids, err := listBids(stub, tenderID)
	if err != nil {
		return err
	}
	leaves := []string{}
	for _, b := range bids {
		if b.Status == BsCommitted {
			leaves = append(leaves, b.Commitment)
		}
	}
	leaves = SortedLeaves(leaves)
	root := ""
	if len(leaves) > 0 {
		if root, err = MerkleRoot(leaves); err != nil {
			return err
		}
	}
	seal := Seal{DocType: objSeal, TenderID: tenderID, Root: root, Leaves: leaves, SealedAt: ts, Count: len(leaves)}
	if err := putObj(stub, seal, objSeal, tenderID); err != nil {
		return err
	}
	switch {
	case len(leaves) == 0:
		t.Status = StFailed
		if err := raiseFlag(stub, tenderID, FlagNoBids, tenderID, "no bids at closing", ts); err != nil {
			return err
		}
	default:
		t.Status = StClosed
		if len(leaves) == 1 {
			if err := raiseFlag(stub, tenderID, FlagSingleBid, tenderID, "only one bid at closing", ts); err != nil {
				return err
			}
		}
		if len(leaves) < t.MinBidders {
			if err := raiseFlag(stub, tenderID, FlagBelowMinBidders, tenderID, fmt.Sprintf("%d bids, minimum %d", len(leaves), t.MinBidders), ts); err != nil {
				return err
			}
		}
	}
	if err := saveTender(stub, t); err != nil {
		return err
	}
	return emit(ctx, EvtTenderSealed, map[string]any{"tenderID": tenderID, "root": root, "count": len(leaves), "status": t.Status})
}

// ApproveOpening (R7) records one TOC member's approval to open. Caller: TOC_MEMBER.
// The k-of-n quorum is recorded here; the actual threshold decryption is off-chain.
func (c *ProcureContract) ApproveOpening(ctx contractapi.TransactionContextInterface, tenderID string) error {
	stub := ctx.GetStub()
	t, err := loadTender(stub, tenderID)
	if err != nil {
		return err
	}
	a, err := requireTOCMember(ctx, t)
	if err != nil {
		return err
	}
	if err := requireStatus(t, StClosed); err != nil {
		return err
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	if ts < t.OpeningAt {
		return fmt.Errorf("openingAt not reached yet")
	}
	if inList(t.OpeningApprovals, a.ID) {
		return fmt.Errorf("member already approved opening")
	}
	t.OpeningApprovals = sortedUnique(append(t.OpeningApprovals, a.ID))
	if len(t.OpeningApprovals) >= OpeningQuorum {
		t.Status = StOpened
	}
	if err := saveTender(stub, t); err != nil {
		return err
	}
	return emit(ctx, EvtOpeningApproved, map[string]any{"tenderID": tenderID, "approvals": len(t.OpeningApprovals), "status": t.Status})
}

// RevealBid (R8) reveals a bid price. Caller: the bidder itself or a TOC_MEMBER.
// A mismatching reveal marks the bid INVALID and raises COMMITMENT_MISMATCH; it returns NO
// error, because an error would roll back the INVALID mark and the flag.
// The returned string is the resulting bid status.
func (c *ProcureContract) RevealBid(ctx contractapi.TransactionContextInterface, tenderID, bidderID string, price int64, salt string) (string, error) {
	a, err := getActor(ctx)
	if err != nil {
		return "", err
	}
	isBidder := a.Role == RoleBidder && a.MSP == MSPBPPA && a.BidderID == bidderID && bidderID != ""
	if !isBidder && a.Role != RoleTOCMember {
		return "", fmt.Errorf("only the bidder itself or a TOC_MEMBER may reveal a bid")
	}
	if err := checkHex64("salt", salt); err != nil {
		return "", err
	}
	if err := checkAmount("price", price); err != nil {
		return "", err
	}
	stub := ctx.GetStub()
	t, err := loadTender(stub, tenderID)
	if err != nil {
		return "", err
	}
	if !isBidder {
		if _, err := requireTOCMember(ctx, t); err != nil {
			return "", err
		}
	}
	if err := requireStatus(t, StOpened); err != nil {
		return "", err
	}
	b, err := loadBid(stub, tenderID, bidderID)
	if err != nil {
		return "", err
	}
	if b.Status != BsCommitted {
		return "", fmt.Errorf("bid is %s, COMMITTED required", b.Status)
	}
	ts, err := now(ctx)
	if err != nil {
		return "", err
	}
	if BidCommitment(tenderID, bidderID, price, salt) == b.Commitment {
		b.Status, b.Price, b.RevealedAt = BsRevealed, price, ts
	} else {
		if !isBidder {
			// a TOC member's wrong reveal must not be able to invalidate the bidder's bid
			return "", fmt.Errorf("commitment mismatch: price/salt do not open the bid commitment")
		}
		b.Status = BsInvalid
		if err := raiseFlag(stub, tenderID, FlagCommitmentMismatch, bidderID, "revealed price/salt does not match the commitment", ts); err != nil {
			return "", err
		}
	}
	if err := saveBid(stub, b); err != nil {
		return "", err
	}
	return b.Status, emit(ctx, EvtBidRevealed, map[string]any{"tenderID": tenderID, "bidderID": bidderID, "status": b.Status})
}

// ---------------------------------------------------------------------------
// R9: evaluation

// FinalizeEvaluation (R9) picks the lowest responsive bid. Caller: TEC_CHAIR of the tender's PEMSP.
// Tie-break on equal price: earliest SubmittedAt, then lexicographic bidderID.
func (c *ProcureContract) FinalizeEvaluation(ctx contractapi.TransactionContextInterface, tenderID string, officialEstimate int64, estimateSalt string, nonResponsive []string) error {
	stub := ctx.GetStub()
	t, err := loadTender(stub, tenderID)
	if err != nil {
		return err
	}
	if _, err := requireRole(ctx, RoleTECChair, t.PEMSP); err != nil {
		return err
	}
	if err := requireStatus(t, StOpened); err != nil {
		return err
	}
	if err := checkAmount("officialEstimate", officialEstimate); err != nil {
		return err
	}
	if err := checkHex64("estimateSalt", estimateSalt); err != nil {
		return err
	}
	if EstimateCommitment(tenderID, officialEstimate, estimateSalt) != t.EstimateCommitment {
		return fmt.Errorf("estimate commitment mismatch: officialEstimate/estimateSalt do not open the published commitment")
	}
	for _, id := range nonResponsive {
		if err := validID("nonResponsive entry", id); err != nil {
			return err
		}
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	bids, err := listBids(stub, tenderID)
	if err != nil {
		return err
	}
	pending := false
	for _, b := range bids {
		if b.Status == BsCommitted {
			pending = true
		}
	}
	if pending && ts < t.OpeningAt+RevealWindow {
		return fmt.Errorf("reveal window still open: unrevealed bids may be invalidated only after openingAt + %d seconds", RevealWindow)
	}
	// ---- all checks passed; writes start here ----
	nr := sortedUnique(nonResponsive)
	prev, err := loadAward(stub, tenderID)
	if err != nil {
		return err
	}
	award := &Award{TenderID: tenderID, Cycle: prev.Cycle + 1, OfficialEstimate: officialEstimate, NonResponsive: nr}
	for i := range bids {
		b := &bids[i]
		if b.Status == BsCommitted {
			b.Status = BsInvalid
			if err := saveBid(stub, b); err != nil {
				return err
			}
			if err := raiseRoundFlag(stub, award.Cycle, tenderID, FlagNotRevealed, b.BidderID, "bid not revealed within the reveal window", ts); err != nil {
				return err
			}
		}
	}
	var cands []Bid
	for _, b := range bids { // bids is sorted by bidderID
		if b.Status != BsRevealed || !b.SecurityVerified || inList(nr, b.BidderID) {
			continue
		}
		bd, err := loadBidder(stub, b.BidderID)
		if errors.Is(err, errNotRegistered) {
			continue // unknown bidder cannot be a candidate
		} else if err != nil {
			return err
		}
		if debarredAt(bd, ts) {
			if err := raiseRoundFlag(stub, award.Cycle, tenderID, FlagDebarredExcluded, b.BidderID, "bidder debarred at evaluation time", ts); err != nil {
				return err
			}
			continue
		}
		cands = append(cands, b)
	}
	if len(cands) == 0 {
		award.Status = StFailed
		if err := raiseRoundFlag(stub, award.Cycle, tenderID, FlagNoResponsiveBid, tenderID, "no responsive bid", ts); err != nil {
			return err
		}
		if err := saveAward(stub, award); err != nil {
			return err
		}
		return emit(ctx, EvtEvaluationFinalized, map[string]any{"tenderID": tenderID, "status": award.Status})
	}
	win := cands[0]
	minP, maxP := cands[0].Price, cands[0].Price
	for _, b := range cands[1:] {
		if b.Price < win.Price || (b.Price == win.Price && (b.SubmittedAt < win.SubmittedAt ||
			(b.SubmittedAt == win.SubmittedAt && b.BidderID < win.BidderID))) {
			win = b
		}
		if b.Price < minP {
			minP = b.Price
		}
		if b.Price > maxP {
			maxP = b.Price
		}
	}
	award.WinnerBidderID, award.WinningPrice, award.Status = win.BidderID, win.Price, StEvaluated
	// integer-only percentage checks (prices and estimate are bounded by MaxAmount)
	if win.Price*100 < officialEstimate*(100-AbnormallyLowPct) {
		if err := raiseRoundFlag(stub, award.Cycle, tenderID, FlagAbnormallyLow, win.BidderID, fmt.Sprintf("price %d is below %d%% of estimate %d", win.Price, 100-AbnormallyLowPct, officialEstimate), ts); err != nil {
			return err
		}
	}
	if win.Price*100 > officialEstimate*(100+AboveEstimatePct) {
		if err := raiseRoundFlag(stub, award.Cycle, tenderID, FlagAboveEstimate, win.BidderID, fmt.Sprintf("price %d is above %d%% of estimate %d", win.Price, 100+AboveEstimatePct, officialEstimate), ts); err != nil {
			return err
		}
	}
	if len(cands) >= PriceClusterMinCandidates && (maxP-minP)*100 < minP*PriceClusterPct {
		if err := raiseRoundFlag(stub, award.Cycle, tenderID, FlagPriceCluster, tenderID, fmt.Sprintf("%d candidate prices within %d%% (min %d, max %d)", len(cands), PriceClusterPct, minP, maxP), ts); err != nil {
			return err
		}
	}
	if err := saveAward(stub, award); err != nil { // AWARD key: PE AND BPPA AND (CAG OR ACC)
		return err
	}
	return emit(ctx, EvtEvaluationFinalized, map[string]any{"tenderID": tenderID, "status": award.Status, "winnerBidderID": win.BidderID, "winningPrice": win.Price})
}

// ---------------------------------------------------------------------------
// R10-R13: award and complaints

// ApproveAward (R10) proposes the award and starts the standstill period. Caller: HOPE of PEMSP.
func (c *ProcureContract) ApproveAward(ctx contractapi.TransactionContextInterface, tenderID string) error {
	stub := ctx.GetStub()
	t, err := loadTender(stub, tenderID)
	if err != nil {
		return err
	}
	if _, err := requireRole(ctx, RoleHOPE, t.PEMSP); err != nil {
		return err
	}
	if err := requireStatus(t, StEvaluated); err != nil {
		return err
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	award, err := loadAward(stub, tenderID)
	if err != nil {
		return err
	}
	award.Status, award.StandstillEndsAt = StAwardProposed, ts+StandstillPeriod
	if err := saveAward(stub, award); err != nil {
		return err
	}
	return emit(ctx, EvtNotificationOfIntention, map[string]any{"tenderID": tenderID, "winnerBidderID": award.WinnerBidderID, "winningPrice": award.WinningPrice, "standstillEndsAt": award.StandstillEndsAt})
}

// FileComplaint (R11) files a complaint during the standstill period. Caller: a BIDDER with a bid.
func (c *ProcureContract) FileComplaint(ctx contractapi.TransactionContextInterface, tenderID, complaintID, groundsHash string) error {
	a, err := requireBidder(ctx)
	if err != nil {
		return err
	}
	if err := validID("complaintID", complaintID); err != nil {
		return err
	}
	if err := checkHex64("groundsHash", groundsHash); err != nil {
		return err
	}
	stub := ctx.GetStub()
	t, err := loadTender(stub, tenderID)
	if err != nil {
		return err
	}
	if t.Status != StAwardProposed && t.Status != StUnderReview {
		return fmt.Errorf("tender is %s, AWARD_PROPOSED or UNDER_REVIEW required", t.Status)
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	if ts >= t.StandstillEndsAt {
		return fmt.Errorf("standstill period ended")
	}
	var b Bid
	if found, err := getObj(stub, &b, objBid, tenderID, a.BidderID); err != nil {
		return err
	} else if !found || b.Status == BsWithdrawn {
		return fmt.Errorf("bidder %s has no bid on tender %s", a.BidderID, tenderID)
	}
	var existing Complaint
	if found, err := getObj(stub, &existing, objComplaint, tenderID, complaintID); err != nil {
		return err
	} else if found {
		return fmt.Errorf("complaint %s already exists", complaintID)
	}
	cycle := t.Cycle
	cp := Complaint{DocType: objComplaint, TenderID: tenderID, ComplaintID: complaintID, BidderID: a.BidderID, GroundsHash: groundsHash, Status: CpOpen, FiledAt: ts, Cycle: cycle}
	if err := putObj(stub, cp, objComplaint, tenderID, complaintID); err != nil {
		return err
	}
	// COMPLAINT key-level policy BPPA AND CAG (report 5.4): appeals are recorded independently.
	// Nothing else is written: UNDER_REVIEW is derived from the OPEN complaints, so filing never needs the PE's peer.
	if err := setOrgsPolicy(stub, objComplaint, []string{tenderID, complaintID}, MSPBPPA, MSPCAG); err != nil {
		return err
	}
	return emit(ctx, EvtComplaintFiled, map[string]any{"tenderID": tenderID, "complaintID": complaintID, "bidderID": a.BidderID})
}

// ResolveComplaint (R12) decides a complaint. Caller: REVIEW_PANEL at BPPAMSP.
// UPHELD sends the tender back to OPENED for re-evaluation; DISMISSED returns it to
// AWARD_PROPOSED once no complaint is open (the original StandstillEndsAt is kept).
func (c *ProcureContract) ResolveComplaint(ctx contractapi.TransactionContextInterface, tenderID, complaintID, decision, decisionHash string) error {
	if _, err := requireRole(ctx, RoleReviewPanel, MSPBPPA); err != nil {
		return err
	}
	if decision != DecisionUpheld && decision != DecisionDismissed {
		return fmt.Errorf("decision must be UPHELD or DISMISSED")
	}
	if err := checkHex64("decisionHash", decisionHash); err != nil {
		return err
	}
	stub := ctx.GetStub()
	t, err := loadTender(stub, tenderID)
	if err != nil {
		return err
	}
	var cp Complaint
	if found, err := getObj(stub, &cp, objComplaint, tenderID, complaintID); err != nil {
		return err
	} else if !found {
		return fmt.Errorf("complaint %s not found", complaintID)
	}
	if cp.Status != CpOpen {
		return fmt.Errorf("complaint is %s, OPEN required", cp.Status)
	}
	if err := requireStatus(t, StUnderReview); err != nil {
		return err
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	cp.Status, cp.DecisionHash, cp.ResolvedAt = decision, decisionHash, ts
	if err := putObj(stub, cp, objComplaint, tenderID, complaintID); err != nil {
		return err
	}
	// The COMPLAINT key keeps the BPPA AND CAG policy set when it was filed.
	others, err := listComplaints(stub, tenderID)
	if err != nil {
		return err
	}
	status := StAwardProposed
	for i := range others {
		o := &others[i]
		// Range queries do not see this tx's own writes, so the complaint just
		// decided still reads as OPEN here: skip it.
		if o.ComplaintID == complaintID || o.Status != CpOpen {
			continue
		}
		if decision == DecisionUpheld {
			o.Status, o.ResolvedAt = CpMoot, ts
			if err := putObj(stub, o, objComplaint, tenderID, o.ComplaintID); err != nil {
				return err
			}
		} else {
			status = StUnderReview
		}
	}
	if decision == DecisionUpheld {
		// No AWARD write: loadTender derives the reverted award from this UPHELD complaint, so the
		// decision needs only the COMPLAINT policy (BPPA AND CAG) and the PE's peer cannot veto it.
		status = StOpened
	}
	return emit(ctx, EvtComplaintResolved, map[string]any{"tenderID": tenderID, "complaintID": complaintID, "decision": decision, "status": status})
}

// FinalizeAward (R13) issues the notification of award. Caller: anyone, after the standstill
// period, with no complaint open.
func (c *ProcureContract) FinalizeAward(ctx contractapi.TransactionContextInterface, tenderID string) error {
	stub := ctx.GetStub()
	t, err := loadTender(stub, tenderID)
	if err != nil {
		return err
	}
	if err := requireStatus(t, StAwardProposed); err != nil {
		return err
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	if ts < t.StandstillEndsAt {
		return fmt.Errorf("standstill period has not ended yet")
	}
	// no OPEN complaint remains: otherwise the derived status would be UNDER_REVIEW and requireStatus would have failed
	award, err := loadAward(stub, tenderID)
	if err != nil {
		return err
	}
	award.Status, award.AwardedAt = StAwarded, ts
	if err := saveAward(stub, award); err != nil {
		return err
	}
	return emit(ctx, EvtNOAIssued, map[string]any{"tenderID": tenderID, "winnerBidderID": award.WinnerBidderID, "winningPrice": award.WinningPrice, "awardedAt": ts})
}

// ---------------------------------------------------------------------------
// R14-R16 (stretch): contract and payment

// RecordPerformanceSecurity (R14) records the winner's performance security and moves the
// tender to CONTRACTED. Caller: ORACLE_BANK. Must be on time (<= AwardedAt + deadline).
func (c *ProcureContract) RecordPerformanceSecurity(ctx contractapi.TransactionContextInterface, tenderID, ref string, amount int64) error {
	if _, err := requireRole(ctx, RoleOracleBank, MSPBank); err != nil {
		return err
	}
	if ref == "" {
		return fmt.Errorf("performance security ref is required")
	}
	if err := checkAmount("amount", amount); err != nil {
		return err
	}
	stub := ctx.GetStub()
	t, err := loadTender(stub, tenderID)
	if err != nil {
		return err
	}
	if err := requireStatus(t, StAwarded); err != nil {
		return err
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	if ts > t.AwardedAt+PerformanceSecurityDeadline {
		return fmt.Errorf("performance security deadline passed")
	}
	award, err := loadAward(stub, tenderID)
	if err != nil {
		return err
	}
	award.Status, award.ContractedAt, award.PerformanceSecRef = StContracted, ts, ref
	if err := saveAward(stub, award); err != nil {
		return err
	}
	return emit(ctx, EvtPerformanceSecurityRecorded, map[string]any{"tenderID": tenderID, "ref": ref, "amount": amount})
}

// FlagAwardLapsed (optional R14b) raises AWARD_LAPSED when the performance security deadline
// has passed without a contract. Caller: anyone.
func (c *ProcureContract) FlagAwardLapsed(ctx contractapi.TransactionContextInterface, tenderID string) error {
	stub := ctx.GetStub()
	t, err := loadTender(stub, tenderID)
	if err != nil {
		return err
	}
	if err := requireStatus(t, StAwarded); err != nil {
		return err
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	if ts <= t.AwardedAt+PerformanceSecurityDeadline {
		return fmt.Errorf("performance security deadline has not passed yet")
	}
	if err := raiseFlag(stub, tenderID, FlagAwardLapsed, t.WinnerBidderID, "no performance security within the deadline", ts); err != nil {
		return err
	}
	return emit(ctx, EvtAwardLapsed, map[string]any{"tenderID": tenderID, "winnerBidderID": t.WinnerBidderID})
}

func milestoneKey(n int) string { return fmt.Sprintf("%010d", n) }

func loadMilestone(stub shim.ChaincodeStubInterface, tid string, n int) (*Milestone, bool, error) {
	var m Milestone
	ok, err := getObj(stub, &m, objMilestone, tid, milestoneKey(n))
	return &m, ok, err
}

// ApproveMilestone (R15) records one approval for a milestone payment. Callers: ENGINEER,
// MONITOR or PE_OFFICIAL (PE_OFFICIAL must belong to the tender's PEMSP). Two distinct roles
// approve the milestone and request payment.
func (c *ProcureContract) ApproveMilestone(ctx contractapi.TransactionContextInterface, tenderID string, n int, evidenceHash string) error {
	a, err := getActor(ctx)
	if err != nil {
		return err
	}
	if a.Role != RoleEngineer && a.Role != RoleMonitor && a.Role != RolePEOfficial {
		return fmt.Errorf("caller role %q may not approve milestones", a.Role)
	}
	if n < 1 {
		return fmt.Errorf("milestone number must be >= 1")
	}
	if err := checkHex64("evidenceHash", evidenceHash); err != nil {
		return err
	}
	stub := ctx.GetStub()
	t, err := loadTender(stub, tenderID)
	if err != nil {
		return err
	}
	if a.Role == RolePEOfficial && a.MSP != t.PEMSP {
		return fmt.Errorf("caller MSP %q is not allowed, MSP %s required", a.MSP, t.PEMSP)
	}
	if err := requireStatus(t, StContracted); err != nil {
		return err
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	m, found, err := loadMilestone(stub, tenderID, n)
	if err != nil {
		return err
	}
	if !found {
		*m = Milestone{TenderID: tenderID, N: n, EvidenceHash: evidenceHash, Status: MsPending, ApprovalRoles: []string{}, Approvers: []string{}}
	}
	if m.Status != MsPending {
		return fmt.Errorf("milestone is %s, PENDING required", m.Status)
	}
	if m.EvidenceHash != evidenceHash {
		return fmt.Errorf("evidenceHash differs from the one already recorded for this milestone")
	}
	if inList(m.ApprovalRoles, a.Role) {
		return fmt.Errorf("role %s already approved this milestone", a.Role)
	}
	m.DocType = objMilestone
	m.ApprovalRoles = sortedUnique(append(m.ApprovalRoles, a.Role))
	m.Approvers = sortedUnique(append(m.Approvers, a.ID))
	evt := EvtMilestoneApprovalRecorded
	if len(m.ApprovalRoles) >= MilestoneApprovals {
		m.Status, m.ApprovedAt = MsApproved, ts
		evt = EvtPaymentRequested
	}
	if err := putObj(stub, m, objMilestone, tenderID, milestoneKey(n)); err != nil {
		return err
	}
	return emit(ctx, evt, map[string]any{"tenderID": tenderID, "n": n, "status": m.Status, "approvals": len(m.ApprovalRoles)})
}

// RecordPayment (R16) records a payment made by the finance system. Caller: ORACLE_IBAS at
// FinanceMSP. A payment later than ApprovedAt + PaymentDeadline raises LATE_PAYMENT.
func (c *ProcureContract) RecordPayment(ctx contractapi.TransactionContextInterface, tenderID string, n int, paymentRef string) error {
	if _, err := requireRole(ctx, RoleOracleIBAS, MSPFinance); err != nil {
		return err
	}
	if paymentRef == "" {
		return fmt.Errorf("paymentRef is required")
	}
	stub := ctx.GetStub()
	m, found, err := loadMilestone(stub, tenderID, n)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("milestone %d of tender %s not found", n, tenderID)
	}
	if m.Status != MsApproved {
		return fmt.Errorf("milestone is %s, APPROVED required", m.Status)
	}
	ts, err := now(ctx)
	if err != nil {
		return err
	}
	m.Status, m.PaymentRef, m.PaidAt = MsPaid, paymentRef, ts
	if err := putObj(stub, m, objMilestone, tenderID, milestoneKey(n)); err != nil {
		return err
	}
	if ts > m.ApprovedAt+PaymentDeadline {
		if err := raiseFlag(stub, tenderID, FlagLatePayment, strconv.Itoa(n), fmt.Sprintf("paid %d seconds after approval", ts-m.ApprovedAt), ts); err != nil {
			return err
		}
	}
	return emit(ctx, EvtPaymentRecorded, map[string]any{"tenderID": tenderID, "n": n, "paymentRef": paymentRef})
}

// ---------------------------------------------------------------------------
// queries (read-only; emit no events)

// GetTender returns a tender.
func (c *ProcureContract) GetTender(ctx contractapi.TransactionContextInterface, tenderID string) (*Tender, error) {
	return loadTender(ctx.GetStub(), tenderID)
}

// GetBid returns one bid (Price is zero until revealed).
func (c *ProcureContract) GetBid(ctx contractapi.TransactionContextInterface, tenderID, bidderID string) (*Bid, error) {
	return loadBid(ctx.GetStub(), tenderID, bidderID)
}

// ListBids returns all bids of a tender sorted by bidderID.
func (c *ProcureContract) ListBids(ctx contractapi.TransactionContextInterface, tenderID string) ([]Bid, error) {
	return listBids(ctx.GetStub(), tenderID)
}

// ListFlags returns all flags of a tender sorted by (code, subject).
func (c *ProcureContract) ListFlags(ctx contractapi.TransactionContextInterface, tenderID string) ([]Flag, error) {
	out := []Flag{}
	err := scan(ctx.GetStub(), objFlag, []string{tenderID}, func(raw []byte) error {
		var f Flag
		if err := json.Unmarshal(raw, &f); err != nil {
			return err
		}
		out = append(out, f)
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].Code != out[j].Code {
			return out[i].Code < out[j].Code
		}
		return out[i].Subject < out[j].Subject
	})
	return out, err
}

// ListComplaints returns all complaints of a tender sorted by complaintID.
func (c *ProcureContract) ListComplaints(ctx contractapi.TransactionContextInterface, tenderID string) ([]Complaint, error) {
	return listComplaints(ctx.GetStub(), tenderID)
}

// GetMilestone returns one milestone record.
func (c *ProcureContract) GetMilestone(ctx contractapi.TransactionContextInterface, tenderID string, n int) (*Milestone, error) {
	m, found, err := loadMilestone(ctx.GetStub(), tenderID, n)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("milestone %d of tender %s not found", n, tenderID)
	}
	return m, nil
}

func loadSeal(stub shim.ChaincodeStubInterface, tid string) (*Seal, error) {
	var s Seal
	ok, err := getObj(stub, &s, objSeal, tid)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("seal for tender %s not found", tid)
	}
	return &s, nil
}

// GetSeal returns the seal (Merkle root and sorted commitments) fixed at closing time.
func (c *ProcureContract) GetSeal(ctx contractapi.TransactionContextInterface, tenderID string) (*Seal, error) {
	return loadSeal(ctx.GetStub(), tenderID)
}

// GetInclusionProof returns the Merkle inclusion proof of a bid commitment in the seal.
func (c *ProcureContract) GetInclusionProof(ctx contractapi.TransactionContextInterface, tenderID, commitment string) (*InclusionProof, error) {
	s, err := loadSeal(ctx.GetStub(), tenderID)
	if err != nil {
		return nil, err
	}
	idx := sort.SearchStrings(s.Leaves, commitment)
	if idx >= len(s.Leaves) || s.Leaves[idx] != commitment {
		return nil, fmt.Errorf("commitment not in the seal of tender %s", tenderID)
	}
	steps, err := Proof(s.Leaves, idx)
	if err != nil {
		return nil, err
	}
	lh, err := LeafHash(commitment)
	if err != nil {
		return nil, err
	}
	return &InclusionProof{Commitment: commitment, Leaf: lh, Index: idx, Steps: steps, Root: s.Root}, nil
}

// VerifyInclusion checks a proof (JSON of InclusionProof) for a commitment against the STORED
// seal root. The leaf hash is recomputed from the commitment; Leaf and Root inside the
// supplied JSON are ignored. A malformed proof yields false.
func (c *ProcureContract) VerifyInclusion(ctx contractapi.TransactionContextInterface, tenderID, commitment, proofJSON string) (bool, error) {
	s, err := loadSeal(ctx.GetStub(), tenderID)
	if err != nil {
		return false, err
	}
	var p InclusionProof
	if err := json.Unmarshal([]byte(proofJSON), &p); err != nil {
		return false, nil
	}
	lh, err := LeafHash(commitment)
	if err != nil {
		return false, nil
	}
	return VerifyProof(lh, p.Steps, s.Root), nil
}
