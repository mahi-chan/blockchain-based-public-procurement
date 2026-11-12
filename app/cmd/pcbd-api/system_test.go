package main

import (
	"os"
	"strings"
	"testing"

	"github.com/hyperledger/fabric-protos-go-apiv2/common"
	"google.golang.org/protobuf/proto"
)

type sysHealth struct {
	up      int
	heights []peerHeight
}

func (s sysHealth) orderersUp() (int, int)        { return s.up, 7 }
func (s sysHealth) peerHeights(bool) []peerHeight { return s.heights }

func TestSystemPagePublicShowsVersionAndHealth(t *testing.T) {
	p, _, _ := newTestPortal(t)
	sha := strings.Repeat("ab12", 10)
	t.Setenv("PCBD_VERSION", sha)
	p.health = sysHealth{6, []peerHeight{{"bppa", 41, true}, {"lged", 40, true}, {"civil", 0, false}}}
	rec := getAs(t, p.handler(), "/system", nil)
	b := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(b, sha) || !strings.Contains(b, "6 of 7") || !strings.Contains(b, ">41<") || !strings.Contains(b, "not reachable") || !strings.Contains(b, "in sync") {
		t.Fatal(rec.Code, b)
	}
	checkPage(t, b)
	p.health = sysHealth{7, []peerHeight{{"bppa", 50, true}, {"lged", 40, true}}}
	if b := getAs(t, p.handler(), "/system", nil).Body.String(); !strings.Contains(b, "not in sync") {
		t.Fatal("a ten-block gap must not read as in sync")
	}
	p.health = nil
	if b := getAs(t, p.handler(), "/system", p.login(t, "lged/pe1")).Body.String(); !strings.Contains(b, "health probe is not available") || !strings.Contains(b, `id="who"`) {
		t.Fatal(b)
	}
}

func TestSystemPageWithoutHistory(t *testing.T) {
	p, _, _ := newTestPortal(t)
	os.Unsetenv("PCBD_VERSION")
	b := getAs(t, p.handler(), "/system", nil).Body.String()
	if !strings.Contains(b, "No deployment recorded yet (started by scripts/showcase.sh)") || !strings.Contains(b, "development build") {
		t.Fatal(b)
	}
}

func TestSystemPageShowsRollback(t *testing.T) {
	p, _, _ := newTestPortal(t)
	hist := []deployment{
		{SHA: strings.Repeat("a", 40), Environment: "staging", Result: "rolled-back", DeployedAt: 1_800_000_000, RolledBack: []string{"portal", "oracle"},
			Images: map[string]string{"portal": "ghcr.io/o/r/portal@sha256:" + strings.Repeat("1", 64)}, Chaincode: ccInfo{"procurechain", "1.0", "procurechain_1.0_showcase_abc", 3},
			CDRunURL: "https://github.com/o/r/actions/runs/1", ChecksURL: "javascript:alert(1)"},
		{SHA: strings.Repeat("b", 40), Environment: "staging", Result: "success", DeployedAt: 1_799_999_000},
	}
	if err := p.st.writeJSON("deploy/history.json", hist); err != nil {
		t.Fatal(err)
	}
	b := getAs(t, p.handler(), "/system", nil).Body.String()
	for _, want := range []string{"rolled-back", "rolled back for: portal, oracle", strings.Repeat("b", 40), "sequence 3", `href="https://github.com/o/r/actions/runs/1"`, "Previous"} {
		if !strings.Contains(b, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(b, "javascript:") {
		t.Fatal("unsafe link rendered")
	}
	checkPage(t, b)
}

func TestPublicDashboardLinksToLoginAndSystem(t *testing.T) {
	b, err := uiEmbed.ReadFile("ui/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`href="/login"`, `href="/system"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("index.html lacks %s", want)
		}
	}
}

func TestNetHealthReadsHeightsAndCaches(t *testing.T) {
	gw := newFakeGW()
	info, _ := proto.Marshal(&common.BlockchainInfo{Height: 12})
	gw.data["bppa/Admin|GetChainInfo|procurement"] = string(info)
	n := &netHealth{gw: gw, channel: "procurement"}
	hs := n.peerHeights(false)
	if len(hs) != 6 || hs[0].Org != "bppa" || !hs[0].OK || hs[0].Height != 12 || hs[1].OK {
		t.Fatalf("%+v", hs)
	}
	up, total := n.orderersUp()
	if total != 7 || up < 0 || up > 7 {
		t.Fatal(up, total)
	}
	gw.data["bppa/Admin|GetChainInfo|procurement"] = "x"
	if n.peerHeights(false)[0].Height != 12 {
		t.Fatal("not cached")
	}
}
