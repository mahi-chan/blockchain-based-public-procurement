// Package fabric is the Fabric Gateway client used by the pcbd tools: the
// organisation table, identity loading, a Session that submits and evaluates
// ProcureContract transactions, and error mapping for CLI output.
package fabric

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Org is one organisation of the consortium (see the "Names, ports and
// identities" table in docs/IMPLEMENTATION_PLAN.md).
type Org struct {
	Key          string // short key used in "org/user" identities
	MSPID        string
	Domain       string
	PeerEndpoint string // host:port on the local machine; empty for client-only orgs
	PeerHost     string // TLS server name of the peer; empty for client-only orgs
}

func peerOrg(key, msp string, port int) Org {
	d := key + ".pcbd.bd"
	return Org{Key: key, MSPID: msp, Domain: d, PeerEndpoint: fmt.Sprintf("localhost:%d", port), PeerHost: "peer0." + d}
}

func clientOrg(key, msp string) Org {
	return Org{Key: key, MSPID: msp, Domain: key + ".pcbd.bd"}
}

// Orgs is the organisation table, keyed by Org.Key.
var Orgs = map[string]Org{
	"bppa":    peerOrg("bppa", "BPPAMSP", 7051),
	"bcc":     peerOrg("bcc", "BCCMSP", 8051),
	"cag":     peerOrg("cag", "CAGMSP", 9051),
	"acc":     peerOrg("acc", "ACCMSP", 10051),
	"civil":   peerOrg("civil", "CivilMSP", 11051),
	"lged":    peerOrg("lged", "LGEDMSP", 14051),
	"bb":      clientOrg("bb", "BankOracleMSP"),
	"finance": clientOrg("finance", "FinanceMSP"),
}

// defaultGatewayOrg serves organisations that run no peer of their own.
const defaultGatewayOrg = "bppa"

// ParseIdentity splits "org/user" and validates both halves. The user part is
// used in a file path, so path separators and ".." are refused.
func ParseIdentity(id string) (Org, string, error) {
	key, user, ok := strings.Cut(id, "/")
	if !ok || user == "" || key == "" {
		return Org{}, "", fmt.Errorf("identity %q must look like org/user, e.g. lged/pe1", id)
	}
	if strings.ContainsAny(user, `/\`) || strings.Contains(user, "..") {
		return Org{}, "", fmt.Errorf("invalid user name %q", user)
	}
	org, ok := Orgs[key]
	if !ok {
		return Org{}, "", fmt.Errorf("unknown organisation %q in identity %q (known: %s)", key, id, strings.Join(orgKeys(), ", "))
	}
	return org, user, nil
}

func orgKeys() []string {
	return []string{"bppa", "bcc", "cag", "acc", "civil", "lged", "bb", "finance"}
}

// gatewayOrg returns the organisation whose peer serves as the gateway for o.
func gatewayOrg(o Org) Org {
	if o.PeerEndpoint == "" {
		return Orgs[defaultGatewayOrg]
	}
	return o
}

func orgDir(networkDir string, o Org) string {
	return filepath.Join(networkDir, "organizations", "peerOrganizations", o.Domain)
}

// userMSPPath is the MSP folder of a user as written by network/scripts/enroll.sh.
func userMSPPath(networkDir string, o Org, user string) string {
	return filepath.Join(orgDir(networkDir, o), "users", user+"@"+o.Domain, "msp")
}

// peerTLSCAPath is the TLS CA certificate used to verify the org's peer.
func peerTLSCAPath(networkDir string, o Org) string {
	return filepath.Join(orgDir(networkDir, o), "peers", o.PeerHost, "tls", "ca.crt")
}

// resolveMSPs maps org keys (or MSP IDs) to MSP IDs.
func resolveMSPs(orgs []string) ([]string, error) {
	if len(orgs) == 0 {
		return nil, fmt.Errorf("no endorsing organisations given")
	}
	out := make([]string, 0, len(orgs))
	for _, name := range orgs {
		if o, ok := Orgs[name]; ok {
			out = append(out, o.MSPID)
			continue
		}
		found := false
		for _, o := range Orgs {
			if o.MSPID == name {
				out = append(out, o.MSPID)
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("unknown organisation %q", name)
		}
	}
	return out, nil
}
