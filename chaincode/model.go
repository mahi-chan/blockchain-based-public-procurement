package main

// Data model and constants for ProcureChain-BD.
//
// DETERMINISM RULES (apply to every file):
//   - Time comes ONLY from stub.GetTxTimestamp() (unix seconds). No time.Now(), no randomness,
//     no external calls.
//   - Go map iteration order never influences state or output; slices are sorted explicitly.
//   - Amounts are int64 whole BDT; no floats. Percentage checks use integer arithmetic.
//   - Fabric keeps only ONE event per transaction (last SetEvent wins), so each contract
//     function emits exactly one event.

// MSP identifiers.
const (
	MSPBPPA    = "BPPAMSP"
	MSPCAG     = "CAGMSP" // Comptroller and Auditor General: co-endorses complaints and awards
	MSPACC     = "ACCMSP" // Anti-Corruption Commission: alternative award witness to CAG
	MSPBank    = "BankOracleMSP"
	MSPFinance = "FinanceMSP"
)

// Roles (X.509 attribute "role").
const (
	RoleRegistrar   = "REGISTRAR"
	RolePEOfficial  = "PE_OFFICIAL"
	RoleBidder      = "BIDDER"
	RoleOracleBank  = "ORACLE_BANK"
	RoleTOCMember   = "TOC_MEMBER"
	RoleTECChair    = "TEC_CHAIR"
	RoleHOPE        = "HOPE"
	RoleReviewPanel = "REVIEW_PANEL"
	RoleEngineer    = "ENGINEER"
	RoleMonitor     = "MONITOR"
	RoleOracleIBAS  = "ORACLE_IBAS"
)

// Certificate attribute names.
const (
	AttrRole     = "role"
	AttrBidderID = "bidderId"
)

// Tender statuses.
const (
	StPublished     = "PUBLISHED"
	StClosed        = "CLOSED"
	StOpened        = "OPENED"
	StEvaluated     = "EVALUATED"
	StAwardProposed = "AWARD_PROPOSED"
	StUnderReview   = "UNDER_REVIEW"
	StAwarded       = "AWARDED"
	StContracted    = "CONTRACTED"
	StFailed        = "FAILED"
)

// Bid statuses.
const (
	BsCommitted = "COMMITTED"
	BsWithdrawn = "WITHDRAWN"
	BsRevealed  = "REVEALED"
	BsInvalid   = "INVALID"
)

// Bidder statuses.
const (
	BrActive   = "ACTIVE"
	BrDebarred = "DEBARRED"
)

// Complaint statuses and decisions.
const (
	CpOpen            = "OPEN"
	CpUpheld          = "UPHELD"
	CpDismissed       = "DISMISSED"
	CpMoot            = "MOOT"
	DecisionUpheld    = "UPHELD"
	DecisionDismissed = "DISMISSED"
)

// Milestone statuses.
const (
	MsPending  = "PENDING"
	MsApproved = "APPROVED"
	MsPaid     = "PAID"
)

// Flag codes (transparency flags written to the ledger; they never block a transaction).
const (
	FlagLateAmendment      = "LATE_AMENDMENT"
	FlagNoBids             = "NO_BIDS"
	FlagSingleBid          = "SINGLE_BID"
	FlagBelowMinBidders    = "BELOW_MIN_BIDDERS"
	FlagCommitmentMismatch = "COMMITMENT_MISMATCH"
	FlagNotRevealed        = "NOT_REVEALED"
	FlagDebarredExcluded   = "DEBARRED_EXCLUDED"
	FlagNoResponsiveBid    = "NO_RESPONSIVE_BID"
	FlagAbnormallyLow      = "ABNORMALLY_LOW"
	FlagAboveEstimate      = "ABOVE_ESTIMATE"
	FlagPriceCluster       = "PRICE_CLUSTER"
	FlagAwardLapsed        = "AWARD_LAPSED"
	FlagLatePayment        = "LATE_PAYMENT"
)

// Event names (one per transaction).
const (
	EvtBidderRegistered            = "BidderRegistered"
	EvtTenderPublished             = "TenderPublished"
	EvtOpeningKeyRegistered        = "OpeningKeyRegistered"
	EvtTenderAmended               = "TenderAmended"
	EvtBidCommitted                = "BidCommitted"
	EvtBidSecurityRecorded         = "BidSecurityRecorded"
	EvtBidWithdrawn                = "BidWithdrawn"
	EvtTenderSealed                = "TenderSealed"
	EvtOpeningApproved             = "OpeningApproved"
	EvtBidRevealed                 = "BidRevealed"
	EvtEvaluationFinalized         = "EvaluationFinalized"
	EvtNotificationOfIntention     = "NotificationOfIntention"
	EvtComplaintFiled              = "ComplaintFiled"
	EvtComplaintResolved           = "ComplaintResolved"
	EvtNOAIssued                   = "NOAIssued"
	EvtBidderDebarred              = "BidderDebarred"
	EvtPerformanceSecurityRecorded = "PerformanceSecurityRecorded"
	EvtAwardLapsed                 = "AwardLapsed"
	EvtMilestoneApprovalRecorded   = "MilestoneApprovalRecorded"
	EvtPaymentRequested            = "PaymentRequested"
	EvtPaymentRecorded             = "PaymentRecorded"
)

// Rule constants. All values are illustrative; configure per Public Procurement Rules.
const (
	LateAmendmentWindow            = 7 * SecondsPerDay // amendment closer than this to ClosingAt is "late"
	MinExtensionAfterLateAmendment = 7 * SecondsPerDay // a late amendment must leave at least this long
	OpeningQuorum                  = 3                 // distinct TOC members needed to open
	RevealWindow                   = 3 * SecondsPerDay // after OpeningAt before unrevealed bids are invalidated
	StandstillPeriod               = 7 * SecondsPerDay
	AbnormallyLowPct               = int64(20) // price < estimate * (100-20)%
	AboveEstimatePct               = int64(10) // price > estimate * (100+10)%
	PriceClusterPct                = int64(1)  // >=3 candidates and (max-min)*100 < min*1
	PriceClusterMinCandidates      = 3
	BidSecurityMinValidity         = 120 * SecondsPerDay // after ClosingAt
	PerformanceSecurityDeadline    = 28 * SecondsPerDay  // after award
	PaymentDeadline                = 30 * SecondsPerDay  // after milestone approval
	MilestoneApprovals             = 2                   // distinct roles among ENGINEER, MONITOR, PE_OFFICIAL

	// MaxAmount bounds prices/estimates so that x*110 can never overflow int64.
	MaxAmount = int64(1_000_000_000_000_000)
)

// MinTenderPeriod gives the minimum publication period (seconds) per procurement method.
// Unknown methods are rejected. Read-only after init; never iterated.
var MinTenderPeriod = map[string]int64{
	"OTM": 28 * SecondsPerDay, // open tender method
	"LTM": 14 * SecondsPerDay, // limited tender method
	"RFQ": 7 * SecondsPerDay,  // request for quotation
}

// Amendment records one tender amendment.
type Amendment struct {
	Version      int    `json:"version"`
	DocHash      string `json:"docHash"`
	ReasonHash   string `json:"reasonHash"`
	NewClosingAt int64  `json:"newClosingAt"`
	At           int64  `json:"at"`
}

// Tender is the on-ledger tender record.
type Tender struct {
	DocType            string      `json:"docType"`
	TenderID           string      `json:"tenderID"`
	PEMSP              string      `json:"peMSP"`
	Title              string      `json:"title"`
	Method             string      `json:"method"`
	DocHash            string      `json:"docHash"`
	EstimateCommitment string      `json:"estimateCommitment"`
	OfficialEstimate   int64       `json:"officialEstimate"`
	BidSecurityAmount  int64       `json:"bidSecurityAmount"`
	MinBidders         int         `json:"minBidders"`
	PublishedAt        int64       `json:"publishedAt"`
	ClosingAt          int64       `json:"closingAt"`
	OpeningAt          int64       `json:"openingAt"`
	Status             string      `json:"status"`
	Version            int         `json:"version"`
	Amendments         []Amendment `json:"amendments"`
	OpeningApprovals   []string    `json:"openingApprovals"`
	WinnerBidderID     string      `json:"winnerBidderID"`
	WinningPrice       int64       `json:"winningPrice"`
	NonResponsive      []string    `json:"nonResponsive"`
	StandstillEndsAt   int64       `json:"standstillEndsAt"`
	OpenComplaints     int         `json:"openComplaints"`
	AwardedAt          int64       `json:"awardedAt"`
	ContractedAt       int64       `json:"contractedAt"`
	PerformanceSecRef  string      `json:"performanceSecurityRef"`
	Cycle              int         `json:"-" metadata:"-"` // evaluation round from AWARD; internal, not part of the JSON view or the contract schema
}

// Award holds the award-stage state of a tender under its own key AWARD(tenderID), which carries the
// strict key-level endorsement policy PE AND BPPA AND (CAG OR ACC). Status is empty until
// FinalizeEvaluation (R9); the TENDER record never holds award-stage data. GetTender merges both.
type Award struct {
	DocType           string   `json:"docType"`
	TenderID          string   `json:"tenderID"`
	Cycle             int      `json:"cycle"`  // evaluation round, +1 per FinalizeEvaluation; complaints record the round they were filed in
	Status            string   `json:"status"` // "", EVALUATED, AWARD_PROPOSED, AWARDED, CONTRACTED or FAILED
	OfficialEstimate  int64    `json:"officialEstimate"`
	NonResponsive     []string `json:"nonResponsive"`
	WinnerBidderID    string   `json:"winnerBidderID"`
	WinningPrice      int64    `json:"winningPrice"`
	StandstillEndsAt  int64    `json:"standstillEndsAt"`
	AwardedAt         int64    `json:"awardedAt"`
	ContractedAt      int64    `json:"contractedAt"`
	PerformanceSecRef string   `json:"performanceSecurityRef"`
}

// Bidder is a registered bidder.
type Bidder struct {
	DocType         string `json:"docType"`
	BidderID        string `json:"bidderID"`
	RegNoHash       string `json:"regNoHash"`
	CertFingerprint string `json:"certFingerprint"`
	Status          string `json:"status"`
	DebarredUntil   int64  `json:"debarredUntil"`
	DebarOrderRef   string `json:"debarOrderRef"`
	RegisteredAt    int64  `json:"registeredAt"`
}

// Bid is a sealed (committed) bid; Price is zero until revealed.
type Bid struct {
	DocType            string `json:"docType"`
	TenderID           string `json:"tenderID"`
	BidderID           string `json:"bidderID"`
	Commitment         string `json:"commitment"`
	PackageCID         string `json:"packageCID"`
	Status             string `json:"status"`
	SubmittedAt        int64  `json:"submittedAt"`
	Price              int64  `json:"price"`
	RevealedAt         int64  `json:"revealedAt"`
	SecurityVerified   bool   `json:"securityVerified"`
	SecurityRef        string `json:"securityRef"`
	SecurityAmount     int64  `json:"securityAmount"`
	SecurityValidUntil int64  `json:"securityValidUntil"`
}

// Seal fixes the set of bid commitments at closing time.
type Seal struct {
	DocType  string   `json:"docType"`
	TenderID string   `json:"tenderID"`
	Root     string   `json:"root"`
	Leaves   []string `json:"leaves"`
	SealedAt int64    `json:"sealedAt"`
	Count    int      `json:"count"`
}

// Complaint is a bidder challenge during the standstill period.
type Complaint struct {
	DocType      string `json:"docType"`
	TenderID     string `json:"tenderID"`
	ComplaintID  string `json:"complaintID"`
	BidderID     string `json:"bidderID"`
	GroundsHash  string `json:"groundsHash"`
	Status       string `json:"status"`
	DecisionHash string `json:"decisionHash"`
	FiledAt      int64  `json:"filedAt"`
	ResolvedAt   int64  `json:"resolvedAt"`
	Cycle        int    `json:"cycle"` // AWARD evaluation round the complaint was filed in
}

// Flag is a transparency flag raised by the rules.
type Flag struct {
	DocType  string `json:"docType"`
	TenderID string `json:"tenderID"`
	Code     string `json:"code"`
	Subject  string `json:"subject"`
	Detail   string `json:"detail"`
	RaisedAt int64  `json:"raisedAt"`
}

// Milestone tracks payment approval for one contract milestone.
type Milestone struct {
	DocType       string   `json:"docType"`
	TenderID      string   `json:"tenderID"`
	N             int      `json:"n"`
	EvidenceHash  string   `json:"evidenceHash"`
	Status        string   `json:"status"`
	ApprovalRoles []string `json:"approvalRoles"` // sorted
	Approvers     []string `json:"approvers"`     // client IDs, sorted
	ApprovedAt    int64    `json:"approvedAt"`
	PaymentRef    string   `json:"paymentRef"`
	PaidAt        int64    `json:"paidAt"`
}

// InclusionProof is returned by GetInclusionProof. Leaf is the hex LEAF HASH
// (SHA-256(0x00||commitment)); Index is the position in the sorted leaf list.
type InclusionProof struct {
	Commitment string      `json:"commitment"`
	Leaf       string      `json:"leaf"`
	Index      int         `json:"index"`
	Steps      []ProofStep `json:"steps"`
	Root       string      `json:"root"`
}

// OpeningKey anchors the SHA-256 of a tender's opening public key (public.json as printed by the dealer).
type OpeningKey struct {
	DocType      string `json:"docType"`
	TenderID     string `json:"tenderID"`
	SHA256       string `json:"sha256"`
	RegisteredBy string `json:"registeredBy"`
	RegisteredAt int64  `json:"registeredAt"`
}
