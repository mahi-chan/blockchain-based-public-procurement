package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var rels = []Relation{
	{Official: "lged/tec1", BidderID: "B003", Relation: "spouse-owner"},
	{Official: "lged/tec2", BidderID: "B009", Relation: "sibling-director"},
	{Official: "lged/tec1", BidderID: "B003", Relation: "spouse-owner"}, // duplicate row
	{Official: "lged/tec1", BidderID: "B002", Relation: "former-employer"},
}

func TestCOIFindsRelatedBidder(t *testing.T) {
	got := conflicts([]string{"lged/tec1", "lged/toc1"}, rels, []string{"B001", "B002", "B003"})
	want := []Conflict{
		{Official: "lged/tec1", Relation: "former-employer", BidderID: "B002"},
		{Official: "lged/tec1", Relation: "spouse-owner", BidderID: "B003"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
}

func TestCOIIgnoresNonMembers(t *testing.T) {
	// tec2 is related to B009, but B009 did not bid; tec1 is not on this committee
	if got := conflicts([]string{"lged/toc1", "lged/tec2"}, rels, []string{"B001", "B003"}); len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestCOIEmpty(t *testing.T) {
	if got := conflicts(nil, rels, []string{"B003"}); len(got) != 0 {
		t.Fatal(got)
	}
	if got := conflicts([]string{"lged/tec1"}, nil, []string{"B003"}); len(got) != 0 {
		t.Fatal(got)
	}
	if got := conflicts([]string{"lged/tec1"}, rels, nil); len(got) != 0 {
		t.Fatal(got)
	}
}

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const relJSON = `[{"official":"lged/tec1","bidderID":"B003","relation":"spouse-owner"}]`
const comJSON = `{"tenderID":"DEMO-A","members":["lged/tec1","lged/toc1"]}`

func coiHarness(t *testing.T, status string) (*harness, string, string) {
	h := newHarness(t)
	h.ledger.results["GetTender"] = `{"status":"` + status + `"}`
	h.ledger.results["ListBids"] = `[{"bidderID":"B001"},{"bidderID":"B003"}]`
	return h, writeFile(t, "rel.json", relJSON), writeFile(t, "com.json", comJSON)
}

func TestCOICommandPrintsConflictAndExits1(t *testing.T) {
	h, rel, com := coiHarness(t, "CLOSED")
	code, out, e := h.run("--as", "civil/public", "coi", "--tender", "DEMO-A", "--relations", rel, "--committee", com)
	if code != 1 || out != "CONFLICT lged/tec1 spouse-owner B003\n" || strings.Contains(e, "ERROR") {
		t.Fatalf("code %d out %q err %q", code, out, e)
	}
	if h.ledger.calls[0].fn != "GetTender" || h.ledger.calls[1].fn != "ListBids" || h.ledger.calls[1].submit {
		t.Fatalf("calls %+v", h.ledger.calls)
	}
}

func TestCOICommandNoConflicts(t *testing.T) {
	h, rel, _ := coiHarness(t, "CLOSED")
	com := writeFile(t, "c.json", `{"tenderID":"DEMO-A","members":["lged/toc1"]}`)
	code, out, _ := h.run("--as", "civil/public", "coi", "--tender", "DEMO-A", "--relations", rel, "--committee", com)
	if code != 0 || out != "no conflicts\n" {
		t.Fatalf("code %d out %q", code, out)
	}
}

// Before opening the chain redacts bidder IDs for non-oversight callers; coi must refuse, never say "no conflicts".
func TestCOIRefusesRedactedBidList(t *testing.T) {
	h, rel, com := coiHarness(t, "CLOSED")
	h.ledger.results["ListBids"] = `[{"commitment":"aa","status":"COMMITTED"},{"commitment":"bb","status":"COMMITTED"}]`
	code, out, e := h.run("--as", "civil/public", "coi", "--tender", "DEMO-A", "--relations", rel, "--committee", com)
	if code == 0 || out != "" || !strings.Contains(e, "confidential") {
		t.Fatalf("code %d out %q err %q", code, out, e)
	}
}

func TestCOIRefusesWhilePublished(t *testing.T) {
	h, rel, com := coiHarness(t, "PUBLISHED")
	code, out, e := h.run("--as", "civil/public", "coi", "--tender", "DEMO-A", "--relations", rel, "--committee", com)
	if code != 1 || out != "" || !strings.Contains(e, "PUBLISHED") {
		t.Fatalf("code %d out %q err %q", code, out, e)
	}
	for _, c := range h.ledger.calls {
		if c.fn == "ListBids" {
			t.Fatal("listed bids of a PUBLISHED tender")
		}
	}
}

func TestCOIInputErrors(t *testing.T) {
	h, rel, com := coiHarness(t, "CLOSED")
	bad := func(name, relContent, comContent string, args ...string) {
		t.Helper()
		r, c := rel, com
		if relContent != "" {
			r = writeFile(t, "r.json", relContent)
		}
		if comContent != "" {
			c = writeFile(t, "c.json", comContent)
		}
		a := append([]string{"--as", "civil/public", "coi", "--tender", "DEMO-A", "--relations", r, "--committee", c}, args...)
		if code, out, _ := h.run(a...); code == 0 || strings.Contains(out, "no conflicts") {
			t.Errorf("%s: code %d out %q", name, code, out)
		}
	}
	bad("relations not json", "nope", "")
	bad("unknown field", `[{"official":"a/b","bidderID":"B1","relation":"x","note":"y"}]`, "")
	bad("empty official", `[{"official":"","bidderID":"B1","relation":"x"}]`, "")
	bad("space in relation", `[{"official":"a/b","bidderID":"B1","relation":"spouse owner"}]`, "")
	bad("committee not json", "", "nope")
	bad("committee other tender", "", `{"tenderID":"OTHER","members":["a/b"]}`)
	bad("committee empty", "", `{"tenderID":"DEMO-A","members":[]}`)
	bad("bad member", "", `{"tenderID":"DEMO-A","members":["a b"]}`)
	if code, _, _ := h.run("--as", "civil/public", "coi", "--tender", "DEMO-A", "--relations", "/nonexistent", "--committee", com); code == 0 {
		t.Error("missing relations file accepted")
	}
	if code, _, _ := h.run("--as", "civil/public", "coi", "--tender", "DEMO-A", "--relations", rel, "--committee", "/nonexistent"); code == 0 {
		t.Error("missing committee file accepted")
	}
	for _, args := range [][]string{
		{"--relations", rel, "--committee", com},
		{"--tender", "T", "--committee", com},
		{"--tender", "T", "--relations", rel},
		{"--tender", "T", "--relations", rel, "--committee", com, "extra"},
	} {
		if code, _, _ := h.run(append([]string{"--as", "civil/public", "coi"}, args...)...); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
	h.ledger.results["ListBids"] = `nope`
	if code, _, _ := h.run("--as", "civil/public", "coi", "--tender", "DEMO-A", "--relations", rel, "--committee", com); code != 1 {
		t.Error("bad ListBids accepted")
	}
	h.ledger.results["GetTender"] = `nope`
	if code, _, _ := h.run("--as", "civil/public", "coi", "--tender", "DEMO-A", "--relations", rel, "--committee", com); code != 1 {
		t.Error("bad GetTender accepted")
	}
}

func TestShippedCOIDataParses(t *testing.T) {
	// scripts/data is what demo.sh feeds to the check: it must name tec1 and B003.
	rl, err := loadRelations("../../../scripts/data/coi-relations.json")
	if err != nil {
		t.Fatal(err)
	}
	cm, err := loadCommittee("../../../scripts/data/committee-DEMO-A.json", "DEMO-A")
	if err != nil {
		t.Fatal(err)
	}
	got := conflicts(cm, rl, []string{"B001", "B002", "B003", "B004", "B005"})
	if len(got) != 1 || got[0] != (Conflict{Official: "lged/tec1", Relation: "spouse-owner", BidderID: "B003"}) {
		t.Fatalf("got %+v", got)
	}
}
