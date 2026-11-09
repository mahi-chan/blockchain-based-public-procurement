package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"pcbd/internal/fabric"
	"pcbd/internal/opening"
	"pcbd/internal/sealed"
)

// offline reports the commands that never touch the ledger and so need no identity.
func offline(cmd string, args []string) bool {
	if len(args) == 0 {
		return false
	}
	return (cmd == "opening" && args[0] == "keygen") || (cmd == "tender" && args[0] == "doc")
}

// defaultHolders is the opening committee: one PE share plus BPPA, CAG, ACC and BCC (3-of-5).
const defaultHolders = "lged/toc1,bppa/toc-bppa,cag/toc-cag,acc/toc-acc,bcc/toc-bcc"

func holderFile(h string) string { return strings.Replace(h, "/", "-", 1) + ".share.json" }

func checkHolders(holders []string) error {
	for _, h := range holders {
		if err := opening.ValidateHolder(h); err != nil {
			return usageError(err.Error())
		}
	}
	return nil
}

func (c *cli) opening(args []string) error {
	if len(args) == 0 {
		return usageError("opening needs a subcommand: keygen, register, partial or reveal")
	}
	switch args[0] {
	case "keygen":
		return c.openingKeygen(args[1:])
	case "partial":
		return c.openingPartial(args[1:])
	case "reveal":
		return c.openingReveal(args[1:])
	case "register":
		return c.openingRegister(args[1:])
	}
	return usageError(fmt.Sprintf("unknown opening subcommand %q", args[0]))
}

func (c *cli) tender(args []string) error {
	if len(args) == 0 || args[0] != "doc" {
		return usageError("tender needs the subcommand: doc")
	}
	return c.tenderDoc(args[1:])
}

func (c *cli) bid(args []string) error {
	if len(args) == 0 {
		return usageError("bid needs a subcommand: seal or submit")
	}
	switch args[0] {
	case "seal":
		return c.bidSeal(args[1:])
	case "submit":
		return c.bidSubmit(args[1:])
	}
	return usageError(fmt.Sprintf("unknown bid subcommand %q", args[0]))
}

// openingRegister anchors the SHA-256 of public.json on chain (RegisterOpeningKey,
// run by the BPPA registrar, the dealer organisation).
func (c *cli) openingRegister(args []string) error {
	var tender, pubFile string
	if err := c.subFlags("opening register", args, func(fs *flag.FlagSet) {
		fs.StringVar(&tender, "tender", "", "")
		fs.StringVar(&pubFile, "pub", "", "")
	}); err != nil {
		return err
	}
	if tender == "" || pubFile == "" {
		return usageError("opening register: --tender and --pub are required")
	}
	pub, err := readPublicKey(pubFile)
	if err != nil {
		return err
	}
	if pub.TenderID != tender {
		return fmt.Errorf("%s is the opening key of tender %q, not %q", pubFile, pub.TenderID, tender)
	}
	h, err := opening.KeyHash(pub)
	if err != nil {
		return err
	}
	l, err := c.d.connect(c.network, c.as)
	if err != nil {
		return err
	}
	defer l.Close()
	if _, err := l.Submit("RegisterOpeningKey", tender, h); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "registered opening key sha256=%s\n", h)
	return nil
}

func (c *cli) openingKeygen(args []string) error {
	var tender, holderList, out string
	var threshold int
	var force bool
	if err := c.subFlags("opening keygen", args, func(fs *flag.FlagSet) {
		fs.StringVar(&tender, "tender", "", "")
		fs.StringVar(&holderList, "holders", defaultHolders, "")
		fs.IntVar(&threshold, "threshold", 3, "")
		fs.StringVar(&out, "out", "", "")
		fs.BoolVar(&force, "force", false, "")
	}); err != nil {
		return err
	}
	holders := splitList(holderList)
	if tender == "" || len(holders) == 0 {
		return usageError("opening keygen: --tender and --holders are required")
	}
	if err := checkHolders(holders); err != nil {
		return err
	}
	if out == "" {
		out = filepath.Join("opening-shares", tender)
	}
	pub, shares, err := opening.Generate(tender, holders, threshold)
	if err != nil {
		return usageError("opening keygen: " + err.Error())
	}
	pj, err := opening.CanonicalBytes(pub)
	if err != nil {
		return err
	}
	files := []string{"public.json"}
	for _, sh := range shares {
		files = append(files, holderFile(sh.Holder))
	}
	if !force { // check every target first: a refusal must leave no partial output
		for _, f := range files {
			if _, err := os.Lstat(filepath.Join(out, f)); err == nil {
				return fmt.Errorf("%s already exists (use --force to overwrite)", filepath.Join(out, f))
			}
		}
	}
	for _, sh := range shares {
		sj, err := json.MarshalIndent(sh, "", "  ")
		if err != nil {
			return err
		}
		if err := sealed.WritePrivateFile(out, holderFile(sh.Holder), sj, force); err != nil {
			return err
		}
	}
	if err := sealed.WritePrivateFile(out, "public.json", pj, force); err != nil {
		return err
	}
	keyHash, err := opening.KeyHash(pub)
	if err != nil {
		return err
	}
	fmt.Fprintf(c.out, "wrote public.json and %d shares (%d-of-%d) to %s\npublic.json sha256=%s\n", len(shares), pub.Threshold, pub.N, out, keyHash)
	fmt.Fprintln(c.err, "NOTE: this machine now holds every share (dealer split). Run it on a neutral organisation's machine, not the procuring entity's. Hand each <org>-<user>.share.json to its holder over a protected channel, give public.json to the PE for the tender document, then shred your copies (shred -u). DKG removes this step (plan Task 11.5).")
	return nil
}

// tenderDocument is the published tender file. Its SHA-256 is the docHash on
// chain, so the opening key is bound to the tender without a chaincode change.
type tenderDocument struct {
	Title       string            `json:"title"`
	Method      string            `json:"method"`
	OpeningKey  opening.PublicKey `json:"openingKey"`
	Attachments []string          `json:"attachments"`
}

func (c *cli) tenderDoc(args []string) error {
	var tender, title, method, pubFile, attach string
	if err := c.subFlags("tender doc", args, func(fs *flag.FlagSet) {
		fs.StringVar(&tender, "tender", "", "")
		fs.StringVar(&title, "title", "", "")
		fs.StringVar(&method, "method", "", "")
		fs.StringVar(&pubFile, "opening-pub", "", "")
		fs.StringVar(&attach, "attach", "", "")
	}); err != nil {
		return err
	}
	if tender == "" || title == "" || method == "" || pubFile == "" {
		return usageError("tender doc: --tender, --title, --method and --opening-pub are required")
	}
	pub, err := readPublicKey(pubFile)
	if err != nil {
		return err
	}
	if pub.TenderID != tender {
		return fmt.Errorf("%s is the opening key of tender %q, not %q", pubFile, pub.TenderID, tender)
	}
	doc, err := json.Marshal(tenderDocument{Title: title, Method: method, OpeningKey: pub, Attachments: splitList(attach)})
	if err != nil {
		return err
	}
	cid, err := c.d.ipfs().Add(doc)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(doc)
	fmt.Fprintf(c.out, "docHash=%s\ncid=%s\n", hex.EncodeToString(sum[:]), cid)
	return nil
}

// trustedKey returns the opening public key a bidder or committee may rely on:
// the one inside the tender document whose SHA-256 is the docHash the chain
// holds for the tender (the chain stores no CID, so the caller names it). If a
// local public.json is given it must be identical.
func (c *cli) trustedKey(l ledger, tender, docCID, pubFile string) (opening.PublicKey, error) {
	var zero opening.PublicKey
	res, err := l.Evaluate("GetTender", tender)
	if err != nil {
		return zero, err
	}
	var t struct {
		DocHash string `json:"docHash"`
	}
	if err := json.Unmarshal(res, &t); err != nil || t.DocHash == "" {
		return zero, fmt.Errorf("unexpected GetTender response for %s (no docHash)", tender)
	}
	doc, err := c.d.ipfs().Cat(docCID)
	if err != nil {
		return zero, err
	}
	if sum := sha256.Sum256(doc); hex.EncodeToString(sum[:]) != t.DocHash {
		return zero, fmt.Errorf("the document at %s does not hash to the docHash of tender %s on chain; refusing its opening key", docCID, tender)
	}
	var td tenderDocument
	if err := json.Unmarshal(doc, &td); err != nil {
		return zero, fmt.Errorf("tender document at %s: %w", docCID, err)
	}
	kj, err := json.Marshal(td.OpeningKey)
	if err != nil {
		return zero, err
	}
	pub, err := opening.ParsePublicKey(kj)
	if err != nil {
		return zero, fmt.Errorf("tender document at %s: %w", docCID, err)
	}
	if pub.TenderID != tender {
		return zero, fmt.Errorf("the opening key in the tender document is for tender %q, not %q", pub.TenderID, tender)
	}
	// The authority is the BPPA registration, not the PE-written document.
	registered, err := l.Evaluate("GetOpeningKey", tender)
	if err != nil {
		if strings.Contains(fabric.ErrorMessage(err), "no opening key registered") { // chaincode's message
			return zero, fmt.Errorf("no registered opening key for tender %s: %w", tender, err)
		}
		return zero, err
	}
	var rk struct {
		SHA256 string `json:"sha256"`
	}
	if err := json.Unmarshal(registered, &rk); err != nil || rk.SHA256 == "" {
		return zero, fmt.Errorf("unexpected GetOpeningKey response for %s", tender)
	}
	got, err := opening.KeyHash(pub)
	if err != nil {
		return zero, err
	}
	if got != rk.SHA256 {
		return zero, fmt.Errorf("the opening key in the tender document (sha256 %s) is not the key registered on chain by BPPA (%s); refusing it", got, rk.SHA256)
	}
	if pubFile != "" {
		local, err := readPublicKey(pubFile)
		if err != nil {
			return zero, err
		}
		if lh, err := opening.KeyHash(local); err != nil || lh != rk.SHA256 {
			return zero, fmt.Errorf("%s differs from the opening key registered on chain", pubFile)
		}
	}
	return pub, nil
}

func readPublicKey(path string) (opening.PublicKey, error) {
	b, err := os.ReadFile(path) // #nosec G304 -- operator-supplied --pub file; content is verified against the on-chain key hash
	if err != nil {
		return opening.PublicKey{}, err
	}
	return opening.ParsePublicKey(b)
}

func (c *cli) bidSeal(args []string) error {
	var tender, pubFile, docCID, priceFile string
	var force bool
	if err := c.subFlags("bid seal", args, func(fs *flag.FlagSet) {
		fs.StringVar(&tender, "tender", "", "")
		fs.StringVar(&priceFile, "price-file", "", "")
		fs.StringVar(&pubFile, "pub", "", "")
		fs.StringVar(&docCID, "doc-cid", "", "")
		fs.BoolVar(&force, "force", false, "")
	}); err != nil {
		return err
	}
	if tender == "" || docCID == "" {
		return usageError("bid seal: --tender and --doc-cid (the CID of the published tender document) are required; --pub is optional and must equal the key in that document")
	}
	price, err := c.readAmount("--price-file", priceFile)
	if err != nil {
		return err
	}
	bidder, err := c.d.attribute(c.network, c.as, "bidderId")
	if err != nil {
		return err
	}
	// Refuse before any irreversible step: a re-run must not silently lose the salt of
	// a bid that is already on chain (SaveSecret below still refuses atomically).
	if !force {
		if ok, err := sealed.SecretExists(c.secrets, tender, bidder); err != nil {
			return err
		} else if ok {
			return fmt.Errorf("secret already exists for %s/%s in %s (use --force to overwrite; the old salt is lost)", tender, bidder, c.secrets)
		}
	}
	l, err := c.d.connect(c.network, c.as)
	if err != nil {
		return err
	}
	defer l.Close()
	pub, err := c.trustedKey(l, tender, docCID, pubFile)
	if err != nil {
		return err
	}
	salt, err := sealed.NewSalt()
	if err != nil {
		return err
	}
	pkg, err := sealed.Encrypt(pub, sealed.Plain{TenderID: tender, BidderID: bidder, Price: price, Salt: salt})
	if err != nil {
		return err
	}
	pj, err := pkg.Marshal()
	if err != nil {
		return err
	}
	cid, err := c.d.ipfs().Add(pj)
	if err != nil {
		return err
	}
	sec := sealed.Secret{TenderID: tender, BidderID: bidder, Price: price, Salt: salt, PackageCID: cid,
		Commitment: sealed.BidCommitment(tender, bidder, price, salt)}
	if err := sealed.SaveSecret(c.secrets, sec, force); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "commitment=%s\ncid=%s\n", sec.Commitment, cid)
	return nil
}

func (c *cli) bidSubmit(args []string) error {
	var tender string
	if err := c.subFlags("bid submit", args, func(fs *flag.FlagSet) {
		fs.StringVar(&tender, "tender", "", "")
	}); err != nil {
		return err
	}
	if tender == "" {
		return usageError("bid submit: --tender is required")
	}
	bidder, err := c.d.attribute(c.network, c.as, "bidderId")
	if err != nil {
		return err
	}
	sec, err := sealed.LoadSecret(c.secrets, tender, bidder)
	if err != nil {
		return err
	}
	if sec.PackageCID == "" {
		return fmt.Errorf("the saved secret for %s/%s has no package CID; run 'bid seal' first", tender, bidder)
	}
	if sealed.BidCommitment(sec.TenderID, sec.BidderID, sec.Price, sec.Salt) != sec.Commitment {
		return fmt.Errorf("the saved secret for %s/%s is inconsistent with its commitment; refusing to submit", tender, bidder)
	}
	l, err := c.d.connect(c.network, c.as)
	if err != nil {
		return err
	}
	defer l.Close()
	res, err := l.Submit("SubmitBid", tender, sec.Commitment, sec.PackageCID)
	if err != nil {
		return err
	}
	c.printResult(res)
	return nil
}

// openedStatus lists the tender statuses at or after OPENED on the normal path
// (FAILED is excluded: it is also the outcome of a close without bids).
func openedStatus(s string) bool {
	switch s {
	case "OPENED", "EVALUATED", "AWARD_PROPOSED", "UNDER_REVIEW", "AWARDED", "CONTRACTED":
		return true
	}
	return false
}

// requireOpened is the CLI-side guard of rule R7: partial decryptions are only
// made and combined once the chain shows the tender OPENED. It is a convenience
// and an audit aid, not a cryptographic guarantee (a holder can compute a partial
// with other software); the on-chain approvals are the real record.
func requireOpened(l ledger, tender string) error {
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
	if !openedStatus(t.Status) {
		return fmt.Errorf("tender %s is %s, opening needs OPENED", tender, t.Status)
	}
	return nil
}

type chainBid struct {
	Commitment string `json:"commitment"`
	PackageCID string `json:"packageCID"`
	Status     string `json:"status"`
}

// fetchPackage reads the bid from the ledger and its package from IPFS.
func (c *cli) fetchPackage(l ledger, tender, bidder string) (chainBid, sealed.Package, error) {
	var b chainBid
	res, err := l.Evaluate("GetBid", tender, bidder)
	if err != nil {
		return b, sealed.Package{}, err
	}
	if err := json.Unmarshal(res, &b); err != nil {
		return b, sealed.Package{}, fmt.Errorf("unexpected GetBid response: %w", err)
	}
	if b.PackageCID == "" {
		return b, sealed.Package{}, fmt.Errorf("bid %s/%s has no package CID on chain", tender, bidder)
	}
	raw, err := c.d.ipfs().Cat(b.PackageCID)
	if err != nil {
		return b, sealed.Package{}, err
	}
	pkg, err := sealed.ParsePackage(raw)
	if err != nil {
		return b, pkg, err
	}
	if pkg.TenderID != tender || pkg.BidderID != bidder {
		return b, pkg, fmt.Errorf("the package at %s is for %s/%s, not %s/%s", b.PackageCID, pkg.TenderID, pkg.BidderID, tender, bidder)
	}
	return b, pkg, nil
}

func (c *cli) openingPartial(args []string) error {
	var tender, bidder, shareFile string
	if err := c.subFlags("opening partial", args, func(fs *flag.FlagSet) {
		fs.StringVar(&tender, "tender", "", "")
		fs.StringVar(&bidder, "bidder", "", "")
		fs.StringVar(&shareFile, "share", "", "")
	}); err != nil {
		return err
	}
	if tender == "" || bidder == "" || shareFile == "" {
		return usageError("opening partial: --tender, --bidder and --share are required")
	}
	raw, err := sealed.ReadPrivateFile(shareFile)
	if err != nil {
		return err
	}
	share, err := opening.ParseShare(raw)
	if err != nil {
		return err
	}
	if share.TenderID != tender {
		return fmt.Errorf("%s is a share of tender %q, not %q", shareFile, share.TenderID, tender)
	}
	if share.Holder != c.as {
		return fmt.Errorf("%s belongs to holder %q but you are acting as %q", shareFile, share.Holder, c.as)
	}
	l, err := c.d.connect(c.network, c.as)
	if err != nil {
		return err
	}
	defer l.Close()
	if err := requireOpened(l, tender); err != nil {
		return err
	}
	_, pkg, err := c.fetchPackage(l, tender, bidder)
	if err != nil {
		return err
	}
	k, err := hex.DecodeString(pkg.K)
	if err != nil {
		return fmt.Errorf("package point K is not hex: %w", err)
	}
	part, err := opening.PartialDecrypt(share, k)
	if err != nil {
		return err
	}
	pj, err := json.Marshal(part)
	if err != nil {
		return err
	}
	fmt.Fprintln(c.out, string(pj))
	return nil
}

func (c *cli) openingReveal(args []string) error {
	var tender, bidder, pubFile, docCID, partialList string
	var dry bool
	if err := c.subFlags("opening reveal", args, func(fs *flag.FlagSet) {
		fs.StringVar(&tender, "tender", "", "")
		fs.StringVar(&bidder, "bidder", "", "")
		fs.StringVar(&pubFile, "pub", "", "")
		fs.StringVar(&docCID, "doc-cid", "", "")
		fs.StringVar(&partialList, "partials", "", "")
		fs.BoolVar(&dry, "dry-run", false, "")
	}); err != nil {
		return err
	}
	files := splitList(partialList)
	if tender == "" || bidder == "" || docCID == "" || len(files) == 0 {
		return usageError("opening reveal: --tender, --bidder, --doc-cid and --partials are required (--pub is optional)")
	}
	var parts []opening.Partial
	for _, f := range files {
		raw, err := os.ReadFile(f) // #nosec G304 -- operator-supplied --partials file; parsed and checked by opening.ParsePartial/Combine
		if err != nil {
			return err
		}
		p, err := opening.ParsePartial(raw)
		if err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		parts = append(parts, p)
	}
	l, err := c.d.connect(c.network, c.as)
	if err != nil {
		return err
	}
	defer l.Close()
	if err := requireOpened(l, tender); err != nil {
		return err
	}
	pub, err := c.trustedKey(l, tender, docCID, pubFile)
	if err != nil {
		return err
	}
	b, pkg, err := c.fetchPackage(l, tender, bidder)
	if err != nil {
		return err
	}
	if !dry && b.Status != "COMMITTED" {
		return fmt.Errorf("bid %s/%s is %s on chain; only a COMMITTED bid can be revealed", tender, bidder, b.Status)
	}
	k, err := hex.DecodeString(pkg.K)
	if err != nil {
		return fmt.Errorf("package point K is not hex: %w", err)
	}
	s, bad, err := opening.CombineVerified(pub, k, parts, func(s []byte) bool {
		_, err := sealed.DecryptWithS(pkg, s)
		return err == nil
	})
	if err != nil {
		return fmt.Errorf("%w (a partial may be wrong or from another package)", err)
	}
	plain, err := sealed.DecryptWithS(pkg, s)
	if err != nil {
		return err
	}
	if len(bad) > 0 {
		fmt.Fprintf(c.err, "warning: excluded wrong partial(s) from: %s\n", strings.Join(bad, ", "))
	}
	if got := sealed.BidCommitment(plain.TenderID, plain.BidderID, plain.Price, plain.Salt); got != b.Commitment {
		return fmt.Errorf("the decrypted bid of %s does not match its on-chain commitment; not revealing", bidder)
	}
	if dry {
		fmt.Fprintf(c.out, "decrypted price=%d\n", plain.Price)
		return nil
	}
	res, err := l.SubmitIdempotent("RevealBid", tender, bidder, fmt.Sprint(plain.Price), plain.Salt)
	if err != nil {
		return err
	}
	fmt.Fprintf(c.out, "status=%s price=%d\n", string(bytes.TrimSpace(res)), plain.Price)
	return nil
}
