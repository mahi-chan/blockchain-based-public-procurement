package main

import "strings"

// Role names equal the role column of network/users.csv (AUDITOR is portal-only: cag/auditor1 has no chaincode role).
const (
	rolePE        = "PE_OFFICIAL"
	roleTEC       = "TEC_CHAIR"
	roleHOPE      = "HOPE"
	roleEngineer  = "ENGINEER"
	roleTOC       = "TOC_MEMBER"
	roleBidder    = "BIDDER"
	roleBank      = "ORACLE_BANK"
	roleRegistrar = "REGISTRAR"
	rolePanel     = "REVIEW_PANEL"
	roleMonitor   = "MONITOR"
	roleAuditor   = "AUDITOR"
)

type rosterEntry struct {
	Identity, Org, Role, Title string
	Login                      bool
}

// roster is every identity this portal serves: the demo accounts (Login) and the simulated competing bidders.
var roster = []rosterEntry{
	{"lged/pe1", "LGED", rolePE, "Procuring entity officer", true},
	{"lged/tec1", "LGED", roleTEC, "Tender evaluation committee chair", true},
	{"lged/hope1", "LGED", roleHOPE, "Head of procuring entity", true},
	{"lged/eng1", "LGED", roleEngineer, "Engineer", true},
	{"lged/toc1", "LGED", roleTOC, "Opening committee member", true},
	{"bppa/toc-bppa", "BPPA", roleTOC, "Opening committee member", true},
	{"cag/toc-cag", "CAG", roleTOC, "Opening committee member", true},
	{"acc/toc-acc", "ACC", roleTOC, "Opening committee member", true},
	{"bcc/toc-bcc", "BCC", roleTOC, "Opening committee member", true},
	{"bppa/bidder1", "BPPA", roleBidder, "Bidder", true},
	{"bppa/bidder2", "BPPA", roleBidder, "Bidder", true},
	{"bb/bank1", "Bangladesh Bank", roleBank, "Bank officer", true},
	{"bppa/registrar1", "BPPA", roleRegistrar, "Registrar", true},
	{"bppa/panel1", "BPPA", rolePanel, "Review panel member", true},
	{"civil/monitor1", "Civil observers", roleMonitor, "Civil monitor", true},
	{"cag/auditor1", "CAG", roleAuditor, "Auditor", true},
	{"bppa/bidder3", "BPPA", roleBidder, "Simulated bidder", false},
	{"bppa/bidder4", "BPPA", roleBidder, "Simulated bidder", false},
	{"bppa/bidder5", "BPPA", roleBidder, "Simulated bidder", false},
}

// tocHolders mirrors cmd/pcbd defaultHolders (threshold 3 of these 5).
var tocHolders = []string{"lged/toc1", "bppa/toc-bppa", "cag/toc-cag", "acc/toc-acc", "bcc/toc-bcc"}

var simulatedBidders = []string{"bppa/bidder3", "bppa/bidder4", "bppa/bidder5"}

// username is the login name of an identity: "lged/pe1" -> "lged-pe1".
func username(identity string) string { return strings.ReplaceAll(identity, "/", "-") }

func rosterByIdentity(id string) (rosterEntry, bool) {
	for _, e := range roster {
		if e.Identity == id {
			return e, true
		}
	}
	return rosterEntry{}, false
}

// rosterByUser finds a login account; the simulated bidders have none.
func rosterByUser(u string) (rosterEntry, bool) {
	for _, e := range roster {
		if e.Login && username(e.Identity) == u {
			return e, true
		}
	}
	return rosterEntry{}, false
}
