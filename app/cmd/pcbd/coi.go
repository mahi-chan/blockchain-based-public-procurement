package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
)

// errConflicts makes `pcbd coi` exit 1 after it has printed the CONFLICT lines.
var errConflicts = errors.New("conflicts of interest found")

const maxCOIFile = 1 << 20

var (
	coiOfficialRe = regexp.MustCompile(`^[a-z0-9]+/[A-Za-z0-9._-]+$`)
	coiBidderRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	coiRelationRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`) // one word: the CONFLICT line stays parseable
)

// Relation is one declared tie between an official (an identity such as lged/tec1, no names)
// and a bidder firm. The relations file is an off-chain input; nothing from it goes on chain.
type Relation struct {
	Official string `json:"official"`
	BidderID string `json:"bidderID"`
	Relation string `json:"relation"`
}

// Conflict is a relation whose official sits on the committee and whose bidder bid.
type Conflict struct {
	Official string
	Relation string
	BidderID string
}

// conflicts returns the relations that tie a committee member to a bidder of the tender,
// without duplicates, sorted by official, bidder, relation.
func conflicts(members []string, rel []Relation, bidders []string) []Conflict {
	onCommittee := make(map[string]bool, len(members))
	for _, m := range members {
		onCommittee[m] = true
	}
	bid := make(map[string]bool, len(bidders))
	for _, b := range bidders {
		bid[b] = true
	}
	seen := map[Conflict]bool{}
	var out []Conflict
	for _, r := range rel {
		cf := Conflict{Official: r.Official, Relation: r.Relation, BidderID: r.BidderID}
		if onCommittee[r.Official] && bid[r.BidderID] && !seen[cf] {
			seen[cf] = true
			out = append(out, cf)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Official != b.Official {
			return a.Official < b.Official
		}
		if a.BidderID != b.BidderID {
			return a.BidderID < b.BidderID
		}
		return a.Relation < b.Relation
	})
	return out
}

func readStrictJSON(path string, v any) error {
	f, err := os.Open(path) // #nosec G304 -- operator-supplied --relations/--committee data file; decoded strictly
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxCOIFile+1))
	if err != nil {
		return err
	}
	if len(data) > maxCOIFile {
		return fmt.Errorf("%s is larger than %d bytes", path, maxCOIFile)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if dec.More() {
		return fmt.Errorf("%s: unexpected data after the JSON value", path)
	}
	return nil
}

func loadRelations(path string) ([]Relation, error) {
	var rel []Relation
	if err := readStrictJSON(path, &rel); err != nil {
		return nil, err
	}
	for i, r := range rel {
		if !coiOfficialRe.MatchString(r.Official) || !coiBidderRe.MatchString(r.BidderID) || !coiRelationRe.MatchString(r.Relation) {
			return nil, fmt.Errorf("%s: entry %d is invalid (official like lged/tec1, bidderID, one-word relation)", path, i)
		}
	}
	return rel, nil
}

func loadCommittee(path, tender string) ([]string, error) {
	var c struct {
		TenderID string   `json:"tenderID"`
		Members  []string `json:"members"`
	}
	if err := readStrictJSON(path, &c); err != nil {
		return nil, err
	}
	if c.TenderID != tender {
		return nil, fmt.Errorf("%s is the committee of %q, not of %q", path, c.TenderID, tender)
	}
	if len(c.Members) == 0 {
		return nil, fmt.Errorf("%s lists no members", path)
	}
	for _, m := range c.Members {
		if !coiOfficialRe.MatchString(m) {
			return nil, fmt.Errorf("%s: invalid member %q", path, m)
		}
	}
	return c.Members, nil
}

// coi prints CONFLICT lines for committee members related to a bidder (exit 1) or "no conflicts".
func (c *cli) coi(args []string) error {
	var tender, relFile, comFile string
	if err := c.subFlags("coi", args, func(fs *flag.FlagSet) {
		fs.StringVar(&tender, "tender", "", "")
		fs.StringVar(&relFile, "relations", "", "")
		fs.StringVar(&comFile, "committee", "", "")
	}); err != nil {
		return err
	}
	if tender == "" || relFile == "" || comFile == "" {
		return usageError("coi needs --tender, --relations and --committee")
	}
	rel, err := loadRelations(relFile)
	if err != nil {
		return err
	}
	members, err := loadCommittee(comFile, tender)
	if err != nil {
		return err
	}
	l, err := c.d.connect(c.network, c.as)
	if err != nil {
		return err
	}
	defer l.Close()
	res, err := l.Evaluate("GetTender", tender)
	if err != nil {
		return err
	}
	var t struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(res, &t); err != nil {
		return fmt.Errorf("unexpected GetTender response: %w", err)
	}
	if t.Status == "PUBLISHED" {
		return fmt.Errorf("tender %s is PUBLISHED: the bidder list is not final before closing", tender)
	}
	res, err = l.Evaluate("ListBids", tender)
	if err != nil {
		return err
	}
	var bids []struct {
		BidderID string `json:"bidderID"`
	}
	if err := json.Unmarshal(res, &bids); err != nil {
		return fmt.Errorf("unexpected ListBids response: %w", err)
	}
	ids := make([]string, 0, len(bids))
	for _, b := range bids {
		if b.BidderID == "" { // redacted: never report "no conflicts" on a list we cannot see
			return fmt.Errorf("bidder identities of tender %s are confidential to this identity until it is opened; run coi as an oversight identity (e.g. cag/auditor1)", tender)
		}
		ids = append(ids, b.BidderID)
	}
	found := conflicts(members, rel, ids)
	if len(found) == 0 {
		fmt.Fprintln(c.out, "no conflicts")
		return nil
	}
	for _, f := range found {
		fmt.Fprintf(c.out, "CONFLICT %s %s %s\n", f.Official, f.Relation, f.BidderID)
	}
	return errConflicts
}
