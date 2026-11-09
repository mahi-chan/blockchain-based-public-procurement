// Command pcbd is the ProcureChain-BD command line client. It talks to the
// Fabric Gateway as one network user and exposes every chaincode function plus
// helpers for the sealed-bid commitments.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"pcbd/internal/fabric"
	"pcbd/internal/ipfs"
	"pcbd/internal/procure"
	"pcbd/internal/sealed"
)

// maxAmount mirrors MaxAmount in chaincode/model.go (10^15 whole BDT).
const maxAmount = int64(1_000_000_000_000_000)

const estimateBidder = procure.EstimateKey

// notInSealMsg is part of the error GetInclusionProof returns for an unknown
// commitment ("commitment not in the seal of tender %s", chaincode/contract.go).
// TestNotInSealMessageMatchesChaincode pins it to the chaincode source.
const notInSealMsg = "not in the seal"

// ledger is the part of fabric.Session the commands use (faked in tests).
type ledger interface {
	Submit(fn string, args ...string) ([]byte, error)
	SubmitIdempotent(fn string, args ...string) ([]byte, error)
	SubmitWithOrgs(orgs []string, fn string, args ...string) ([]byte, error)
	Evaluate(fn string, args ...string) ([]byte, error)
	Close()
}

// blobStore is the part of ipfs.Kubo the commands use (faked in tests).
type blobStore interface {
	Add(data []byte) (string, error)
	Cat(cid string) ([]byte, error)
}

type deps struct {
	stdin     io.Reader
	getenv    func(string) string
	ipfs      func() blobStore
	connect   func(networkDir, user string) (ledger, error)
	attribute func(networkDir, user, name string) (string, error)
}

func realDeps() deps {
	return deps{
		stdin:  os.Stdin,
		getenv: os.Getenv,
		ipfs: func() blobStore {
			return ipfs.Kubo{API: os.Getenv("PCBD_IPFS_API")}
		},
		connect: func(networkDir, user string) (ledger, error) {
			return fabric.Connect(networkDir, user)
		},
		attribute: func(networkDir, user, name string) (string, error) {
			id, err := fabric.LoadIdentity(networkDir, user)
			if err != nil {
				return "", err
			}
			v, ok := id.Attribute(name)
			if !ok {
				return "", fmt.Errorf("the certificate of %s has no %q attribute", user, name)
			}
			return v, nil
		},
	}
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, realDeps()))
}

const usageText = `Usage: pcbd [global flags] <command> [arguments]

Global flags (each also settable by environment variable):
  --network <dir>   network directory with organizations/ (PCBD_NETWORK, default ./network)
  --as <org/user>   identity to act as, e.g. lged/pe1 (PCBD_AS)
  --secrets <dir>   local directory for bid secrets (PCBD_SECRETS, default ./.pcbd)
  IPFS (Kubo RPC) is read from PCBD_IPFS_API (default http://127.0.0.1:5001).

Commands:
  invoke [--endorsers org1,org2] <Fn> [args...]
                           submit a transaction and wait for it to commit; --endorsers forces the
                           endorsing orgs (fallback if discovery misses a key-level policy).
                           Do not pass secrets (salts) through invoke: use reveal and
                           finalize-evaluation, which read them from the secret store.
  query <Fn> [args...]     evaluate a read-only function
  commit-estimate --tender T --estimate-file F|- [--force]
                           commit to the official estimate; saves the salt locally. The amount is read
                           from a 0600 file or stdin (-), never from the command line
  commit-bid --tender T --price-file F|- [--package-cid C] [--force]
                           commit to a bid (bidder ID from the certificate); saves the salt locally
  reveal --tender T [--bidder B]
                           reveal a bid from the saved secret (RevealBid)
  finalize-evaluation --tender T --milestones A1,A2,... [--non-responsive B1,B2] [--endorsers org1,org2]
                           open the estimate commitment from the saved secret (FinalizeEvaluation);
                           --milestones is the payment schedule (one amount per milestone, summing to the winning price)
  verify-bid --tender T --commitment C
                           check a commitment against the sealed Merkle root
  flags <tender>           list transparency flags raised on a tender
  verify-attestation --kind guarantee|performance|payment --tender T [--bidder B | --milestone N] [--amount A] --jws FILE --pub FILE
                           audit an oracle JWS: ES256 signature under the pinned public key (bank-es256.pub.pem or
                           ibas-es256.pub.pem), claims equal the on-chain record, and <serial>.<sha256 of the JWS> equals the
                           on-chain reference (securityRef, performanceSecurityRef or paymentRef); expiry is not checked
  coi --tender T --relations FILE --committee FILE
                           conflict-of-interest check: prints "CONFLICT <official> <relation> <bidderID>" for each
                           committee member related to a bidder (exit 1), else "no conflicts"; refused while PUBLISHED

Sealed bids and 3-of-5 threshold opening:
  opening keygen --tender T [--holders org/user,...] [--threshold 3] [--out opening-shares/T] [--force]
                           dealer split of a new tender opening key: public.json and one
                           <org>-<user>.share.json per holder (0600 in a 0700 directory); default holders
                           lged/toc1,bppa/toc-bppa,cag/toc-cag,acc/toc-acc,bcc/toc-bcc; no organisation may
                           hold threshold-1 or more shares; run on a neutral org's machine; needs no --as
  tender doc --tender T --title S --method M --opening-pub FILE [--attach CID,...]
                           build tender.json, add it to IPFS, print docHash=<sha256> and cid=<cid>; needs no --as
  bid seal --tender T --price-file F|- --doc-cid CID [--pub FILE] [--force]
                           encrypt the bid to the opening key from the tender document (its SHA-256 must
                           equal the on-chain docHash and the key the on-chain registered hash; --pub must match), add the package to IPFS, save the
                           secret; refuses to replace an existing secret without --force
  bid submit --tender T    SubmitBid from the saved secret (commitment and package CID)
  opening register --tender T --pub FILE
                           anchor the SHA-256 of public.json on chain (RegisterOpeningKey; run as bppa/registrar1
                           after the tender is published); bids and reveals trust only this registered hash.
                           Write-once: the CLI hashes the file itself; a wrong hash sent by a raw
                           'invoke RegisterOpeningKey' cannot be corrected and makes the tender unbiddable
  opening partial --tender T --bidder B --share FILE
                           print this holder's partial decryption; refused unless the tender is OPENED on chain
  opening reveal --tender T --bidder B --doc-cid CID [--pub FILE] --partials F1,F2,F3 [--dry-run]
                           combine partials, decrypt, check the on-chain commitment, then RevealBid
                           (run as a TOC member); --dry-run only prints the decrypted price

Environment: PCBD_CHANNEL, PCBD_CHAINCODE, PCBD_CONTRACT, PCBD_PEER_ENDPOINT,
PCBD_{EVALUATE,ENDORSE,SUBMIT,COMMIT}_TIMEOUT.
`

type cli struct {
	d       deps
	out     io.Writer
	err     io.Writer
	network string
	as      string
	secrets string
}

func run(args []string, stdout, stderr io.Writer, d deps) int {
	c := &cli{d: d, out: stdout, err: stderr}
	def := func(env, fallback string) string {
		if v := d.getenv(env); v != "" {
			return v
		}
		return fallback
	}
	fs := flag.NewFlagSet("pcbd", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&c.network, "network", def("PCBD_NETWORK", "./network"), "")
	fs.StringVar(&c.as, "as", d.getenv("PCBD_AS"), "")
	fs.StringVar(&c.secrets, "secrets", def("PCBD_SECRETS", "./.pcbd"), "")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			fmt.Fprint(stdout, usageText)
			return 0
		}
		fmt.Fprintf(stderr, "pcbd: %v\n\n%s", err, usageText)
		return 2
	}
	rest := fs.Args()
	if len(rest) == 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}
	cmd, cargs := rest[0], rest[1:]
	if cmd == "help" {
		fmt.Fprint(stdout, usageText)
		return 0
	}
	switch cmd {
	case "invoke", "query", "commit-estimate", "commit-bid", "reveal", "finalize-evaluation", "verify-bid", "flags",
		"opening", "tender", "bid", "coi", "verify-attestation":
	default:
		fmt.Fprintf(stderr, "pcbd: unknown command %q\n\n%s", cmd, usageText)
		return 2
	}
	if c.as == "" && !offline(cmd, cargs) {
		fmt.Fprintf(stderr, "pcbd: --as <org/user> is required (or set PCBD_AS)\n")
		return 2
	}
	var err error
	switch cmd {
	case "invoke":
		err = c.callFn(true, cargs)
	case "query":
		err = c.callFn(false, cargs)
	case "commit-estimate":
		err = c.commitEstimate(cargs)
	case "commit-bid":
		err = c.commitBid(cargs)
	case "reveal":
		err = c.reveal(cargs)
	case "finalize-evaluation":
		err = c.finalizeEvaluation(cargs)
	case "verify-bid":
		err = c.verifyBid(cargs)
	case "flags":
		err = c.flags(cargs)
	case "opening":
		err = c.opening(cargs)
	case "tender":
		err = c.tender(cargs)
	case "bid":
		err = c.bid(cargs)
	case "coi":
		err = c.coi(cargs)
	case "verify-attestation":
		err = c.verifyAttestation(cargs)
	}
	return c.finish(err)
}

// usageError marks mistakes in command arguments (exit code 2).
type usageError string

func (e usageError) Error() string { return string(e) }

func (c *cli) finish(err error) int {
	if err == nil {
		return 0
	}
	if err == errConflicts { // the CONFLICT lines are the message
		return 1
	}
	if u, ok := err.(usageError); ok {
		fmt.Fprintf(c.err, "pcbd: %s\n", string(u))
		return 2
	}
	fmt.Fprintf(c.err, "ERROR: %s\n", fabric.ErrorMessage(err))
	return 1
}

func (c *cli) subFlags(name string, args []string, setup func(*flag.FlagSet)) error {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	setup(fs)
	if err := fs.Parse(args); err != nil {
		return usageError(fmt.Sprintf("%s: %v", name, err))
	}
	if fs.NArg() > 0 {
		return usageError(fmt.Sprintf("%s: unexpected argument %q", name, fs.Arg(0)))
	}
	return nil
}

func (c *cli) callFn(submit bool, args []string) error {
	if len(args) == 0 {
		return usageError("invoke/query need a function name, e.g. query GetTender T1")
	}
	var endorsers []string
	if submit && strings.HasPrefix(args[0], "--endorsers") {
		list, rest, err := parseEndorsers(args)
		if err != nil {
			return err
		}
		endorsers, args = list, rest
		if len(args) == 0 {
			return usageError("invoke --endorsers needs a function name after it")
		}
	}
	l, err := c.d.connect(c.network, c.as)
	if err != nil {
		return err
	}
	defer l.Close()
	var res []byte
	if len(endorsers) > 0 {
		res, err = l.SubmitWithOrgs(endorsers, args[0], args[1:]...)
	} else if submit {
		res, err = l.Submit(args[0], args[1:]...)
	} else {
		res, err = l.Evaluate(args[0], args[1:]...)
	}
	if err != nil {
		return err
	}
	c.printResult(res)
	return nil
}

// parseEndorsers accepts "--endorsers a,b" or "--endorsers=a,b" at the start of args.
func parseEndorsers(args []string) (list, rest []string, err error) {
	var val string
	switch {
	case strings.HasPrefix(args[0], "--endorsers="):
		val, rest = strings.TrimPrefix(args[0], "--endorsers="), args[1:]
	case args[0] == "--endorsers" && len(args) > 1:
		val, rest = args[1], args[2:]
	default:
		return nil, nil, usageError("--endorsers needs a comma separated list of orgs, e.g. --endorsers lged,bppa,bcc")
	}
	list = splitList(val)
	if len(list) == 0 {
		return nil, nil, usageError("--endorsers list is empty")
	}
	return list, rest, nil
}

func (c *cli) printResult(res []byte) {
	if s := strings.TrimRight(string(res), "\n"); s != "" {
		fmt.Fprintln(c.out, s)
	}
}

func checkAmount(name string, v int64) error {
	if v <= 0 || v > maxAmount {
		return usageError(fmt.Sprintf("%s must be between 1 and %d", name, maxAmount))
	}
	return nil
}

// readAmount reads a price or estimate from a file (mode 0600, no group/world bits) or from
// stdin ("-"), never from argv, where it would show in `ps` and shell history.
func (c *cli) readAmount(flagName, path string) (int64, error) {
	if path == "" {
		return 0, usageError(flagName + " is required: a 0600 file holding the amount, or - for stdin (amounts are not accepted on the command line)")
	}
	var r io.Reader
	if path == "-" {
		if c.d.stdin == nil {
			return 0, usageError(flagName + " -: no standard input")
		}
		r = c.d.stdin
	} else {
		st, err := os.Stat(path)
		if err != nil {
			return 0, err
		}
		if !st.Mode().IsRegular() || st.Mode().Perm()&0o077 != 0 {
			return 0, fmt.Errorf("%s: %s must be a regular file readable only by you (chmod 600 %s)", flagName, path, path)
		}
		f, err := os.Open(path) // #nosec G304 -- operator-chosen amount file; mode checked above
		if err != nil {
			return 0, err
		}
		defer f.Close()
		r = f
	}
	b, err := io.ReadAll(io.LimitReader(r, 64))
	if err != nil {
		return 0, err
	}
	v, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0, usageError(flagName + ": the file must contain one whole number")
	}
	if err := checkAmount(flagName, v); err != nil {
		return 0, err
	}
	return v, nil
}

func (c *cli) commitEstimate(args []string) error {
	var tender string
	var estimateFile string
	var force bool
	if err := c.subFlags("commit-estimate", args, func(fs *flag.FlagSet) {
		fs.StringVar(&tender, "tender", "", "")
		fs.StringVar(&estimateFile, "estimate-file", "", "")
		fs.BoolVar(&force, "force", false, "")
	}); err != nil {
		return err
	}
	if tender == "" {
		return usageError("commit-estimate: --tender is required")
	}
	estimate, err := c.readAmount("--estimate-file", estimateFile)
	if err != nil {
		return err
	}
	salt, err := sealed.NewSalt()
	if err != nil {
		return err
	}
	sec := sealed.Secret{TenderID: tender, BidderID: estimateBidder, Price: estimate, Salt: salt,
		Commitment: sealed.EstimateCommitment(tender, estimate, salt)}
	if err := sealed.SaveSecret(c.secrets, sec, force); err != nil {
		return err
	}
	fmt.Fprintln(c.out, sec.Commitment)
	return nil
}

func (c *cli) commitBid(args []string) error {
	var tender, cid, priceFile string
	var force bool
	if err := c.subFlags("commit-bid", args, func(fs *flag.FlagSet) {
		fs.StringVar(&tender, "tender", "", "")
		fs.StringVar(&priceFile, "price-file", "", "")
		fs.StringVar(&cid, "package-cid", "", "")
		fs.BoolVar(&force, "force", false, "")
	}); err != nil {
		return err
	}
	if tender == "" {
		return usageError("commit-bid: --tender is required")
	}
	price, err := c.readAmount("--price-file", priceFile)
	if err != nil {
		return err
	}
	bidder, err := c.d.attribute(c.network, c.as, "bidderId")
	if err != nil {
		return err
	}
	salt, err := sealed.NewSalt()
	if err != nil {
		return err
	}
	sec := sealed.Secret{TenderID: tender, BidderID: bidder, Price: price, Salt: salt, PackageCID: cid,
		Commitment: sealed.BidCommitment(tender, bidder, price, salt)}
	if err := sealed.SaveSecret(c.secrets, sec, force); err != nil {
		return err
	}
	fmt.Fprintln(c.out, sec.Commitment)
	return nil
}

func (c *cli) reveal(args []string) error {
	var tender, bidder string
	if err := c.subFlags("reveal", args, func(fs *flag.FlagSet) {
		fs.StringVar(&tender, "tender", "", "")
		fs.StringVar(&bidder, "bidder", "", "")
	}); err != nil {
		return err
	}
	if tender == "" {
		return usageError("reveal: --tender is required")
	}
	if bidder == "" {
		var err error
		if bidder, err = c.d.attribute(c.network, c.as, "bidderId"); err != nil {
			return usageError("reveal: pass --bidder, the certificate has no bidderId: " + err.Error())
		}
	}
	sec, err := sealed.LoadSecret(c.secrets, tender, bidder)
	if err != nil {
		return err
	}
	// A wrong reveal by the bidder is irreversible (rule R8 marks the bid INVALID),
	// so refuse locally if the stored fields do not reproduce the stored commitment.
	if got := sealed.BidCommitment(sec.TenderID, sec.BidderID, sec.Price, sec.Salt); got != sec.Commitment {
		return fmt.Errorf("the saved secret for %s/%s is inconsistent with its commitment; refusing to reveal (it would mark the bid INVALID)", tender, bidder)
	}
	l, err := c.d.connect(c.network, c.as)
	if err != nil {
		return err
	}
	defer l.Close()
	// The stored secret may belong to a different bid than the one on chain (a re-run of
	// commit-bid --force after submitting): a reveal of it would mark the bid INVALID for good.
	raw, err := l.Evaluate("GetBid", sec.TenderID, sec.BidderID)
	if err != nil {
		return err
	}
	var onChain procure.ChainBid
	if err := json.Unmarshal(raw, &onChain); err != nil {
		return fmt.Errorf("unexpected GetBid response: %w", err)
	}
	if onChain.Commitment != sec.Commitment {
		return fmt.Errorf("the saved secret for %s/%s does not match the commitment on chain (%s, saved %s); refusing to reveal (it would mark the bid INVALID)", tender, bidder, onChain.Commitment, sec.Commitment)
	}
	// A mismatch by the bidder itself returns status INVALID without error (rule R8):
	// that is a successful transaction, so the status is printed and the exit code is 0.
	res, err := l.SubmitIdempotent("RevealBid", sec.TenderID, sec.BidderID, fmt.Sprint(sec.Price), sec.Salt)
	if err != nil {
		return err
	}
	c.printResult(res)
	return nil
}

func (c *cli) verifyBid(args []string) error {
	var tender, commitment string
	if err := c.subFlags("verify-bid", args, func(fs *flag.FlagSet) {
		fs.StringVar(&tender, "tender", "", "")
		fs.StringVar(&commitment, "commitment", "", "")
	}); err != nil {
		return err
	}
	if tender == "" || commitment == "" {
		return usageError("verify-bid: --tender and --commitment are required")
	}
	l, err := c.d.connect(c.network, c.as)
	if err != nil {
		return err
	}
	defer l.Close()
	proof, err := l.Evaluate("GetInclusionProof", tender, commitment)
	if err != nil {
		if strings.Contains(fabric.ErrorMessage(err), notInSealMsg) {
			fmt.Fprintln(c.out, "included: false")
			return nil
		}
		return err
	}
	ok, err := l.Evaluate("VerifyInclusion", tender, commitment, string(proof))
	if err != nil {
		return err
	}
	fmt.Fprintf(c.out, "included: %s\n", strings.TrimSpace(string(ok)))
	return nil
}

func (c *cli) flags(args []string) error {
	if len(args) != 1 {
		return usageError("flags needs exactly one argument: the tender ID")
	}
	l, err := c.d.connect(c.network, c.as)
	if err != nil {
		return err
	}
	defer l.Close()
	res, err := l.Evaluate("ListFlags", args[0])
	if err != nil {
		return err
	}
	var list []struct {
		Code    string `json:"code"`
		Subject string `json:"subject"`
		Detail  string `json:"detail"`
	}
	if err := json.Unmarshal(res, &list); err != nil {
		return fmt.Errorf("unexpected ListFlags response: %w", err)
	}
	for _, f := range list {
		fmt.Fprintf(c.out, "%s %s %s\n", f.Code, f.Subject, f.Detail)
	}
	return nil
}

func (c *cli) finalizeEvaluation(args []string) error {
	var tender, nonResp, endorsers, milestones string
	if err := c.subFlags("finalize-evaluation", args, func(fs *flag.FlagSet) {
		fs.StringVar(&tender, "tender", "", "")
		fs.StringVar(&milestones, "milestones", "", "")
		fs.StringVar(&nonResp, "non-responsive", "", "")
		fs.StringVar(&endorsers, "endorsers", "", "")
	}); err != nil {
		return err
	}
	if tender == "" {
		return usageError("finalize-evaluation: --tender is required")
	}
	sec, err := sealed.LoadSecret(c.secrets, tender, estimateBidder)
	if err != nil {
		return err
	}
	if sealed.EstimateCommitment(sec.TenderID, sec.Price, sec.Salt) != sec.Commitment {
		return fmt.Errorf("the saved estimate secret for %s is inconsistent with its commitment; refusing to submit", tender)
	}
	listJSON, err := json.Marshal(splitList(nonResp))
	if err != nil {
		return err
	}
	var amounts []int64
	for _, m := range splitList(milestones) {
		v, err := strconv.ParseInt(m, 10, 64)
		if err != nil {
			return usageError(fmt.Sprintf("finalize-evaluation: --milestones must be comma-separated whole amounts, got %q", m))
		}
		amounts = append(amounts, v)
	}
	if len(amounts) == 0 {
		return usageError("finalize-evaluation: --milestones is required (the payment schedule, summing to the winning price)")
	}
	schedJSON, err := json.Marshal(amounts)
	if err != nil {
		return err
	}
	orgs := splitList(endorsers)
	l, err := c.d.connect(c.network, c.as)
	if err != nil {
		return err
	}
	defer l.Close()
	fnArgs := []string{tender, fmt.Sprint(sec.Price), sec.Salt, string(listJSON), string(schedJSON)}
	var res []byte
	if len(orgs) > 0 {
		res, err = l.SubmitWithOrgs(orgs, "FinalizeEvaluation", fnArgs...)
	} else {
		res, err = l.Submit("FinalizeEvaluation", fnArgs...)
	}
	if err != nil {
		return err
	}
	c.printResult(res)
	return nil
}

// splitList splits a comma separated list, trimming blanks and dropping empty
// items. It never returns nil, so it marshals to [] in JSON.
func splitList(v string) []string {
	out := []string{}
	for _, item := range strings.Split(v, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}
