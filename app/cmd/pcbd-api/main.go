// Command pcbd-api is the read-mostly public transparency portal: a JSON API and a static dashboard over
// the civil observer peer. It listens on loopback unless --public is given.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"pcbd/internal/fabric"
	"pcbd/internal/ipfs"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "pcbd-api:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "accounts" {
		return accountsCmd(args[1:])
	}
	fs := flag.NewFlagSet("pcbd-api", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:8090", "listen address")
	public := fs.Bool("public", false, "allow a non-loopback --listen address")
	network := fs.String("network", "./network", "network directory with organizations/")
	as := fs.String("as", "civil/public", "identity for reads (the civil observer peer)")
	demo := fs.Bool("demo-actors", false, "enable POST /api/tx/{fn} (server holds user keys; loopback only)")
	stateRoot := fs.String("state", defaultStateDir(os.Getenv), "state directory (accounts, sessions, custodial secrets); no directory means public pages only")
	scale := fs.String("timescale", "real", "rule time scale of the chaincode build: real, demo or showcase")
	ipfsAPI := fs.String("ipfs-api", envOr("PCBD_IPFS_API", ipfs.DefaultAPI), "Kubo RPC address")
	var pc portalConfig
	fs.StringVar(&pc.BankURL, "bank-url", "https://127.0.0.1:8091", "bank oracle URL")
	fs.StringVar(&pc.BankCA, "bank-ca", "", "bank oracle TLS CA (default <state>/oracle/bank-tls.crt)")
	fs.StringVar(&pc.OracleCert, "oracle-client-cert", "", "portal client certificate for the oracle (default <state>/oracle-client/portal.crt)")
	fs.StringVar(&pc.OracleKey, "oracle-client-key", "", "portal client key for the oracle (default <state>/oracle-client/portal.key)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ts, ok := timescales[*scale]
	if !ok {
		return fmt.Errorf("--timescale %q must be real, demo or showcase", *scale)
	}
	defStr(&pc.BankCA, filepath.Join(*stateRoot, "oracle", "bank-tls.crt"))
	defStr(&pc.OracleCert, filepath.Join(*stateRoot, "oracle-client", "portal.crt"))
	defStr(&pc.OracleKey, filepath.Join(*stateRoot, "oracle-client", "portal.key"))
	if err := checkListen(*listen, *public); err != nil {
		return err
	}
	if *demo {
		if err := checkListen(*listen, false); err != nil {
			return errors.New("--demo-actors needs a loopback --listen: " + err.Error())
		}
	}
	cfg, err := fabric.ConfigFromEnv(os.Getenv)
	if err != nil {
		return err
	}
	cfg.NetworkDir, cfg.User = *network, *as
	s, err := fabric.ConnectConfig(cfg)
	if err != nil {
		return err
	}
	defer s.Close()

	a := &api{led: s, idx: map[string]*entry{}}
	gw := newPool(cfg)
	defer gw.Close()
	if *demo {
		log.Println("WARNING: --demo-actors holds user private keys in this process; demo use only, never production")
		a.tx = poolTx(gw)
	}
	if err := attachPortal(a, *stateRoot, gw, ipfs.Kubo{API: *ipfsAPI}, ts, pc); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go a.follow(ctx, s)

	srv := &http.Server{
		Addr:              *listen,
		Handler:           a.routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	log.Printf("portal on http://%s/", *listen)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-done
	return nil
}

// follow replays all chaincode events from block 0 into the tender index and keeps following,
// reconnecting with a pause; the index is rebuilt on restart (the ledger stays the source of truth).
func (a *api) follow(ctx context.Context, s *fabric.Session) {
	var next uint64
	for ctx.Err() == nil {
		ch, err := s.Events(ctx, next)
		if err != nil {
			log.Println("events:", fabric.ErrorMessage(err))
		} else {
			for ev := range ch {
				a.track(ev.EventName, ev.Payload, ev.TransactionID, ev.BlockNumber)
				next = ev.BlockNumber // re-reading this block on reconnect is harmless: track is idempotent
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func defStr(p *string, def string) {
	if *p == "" {
		*p = def
	}
}

// poolTx adapts the pool to the --demo-actors submitter.
func poolTx(g interface {
	SubmitDemo(identity, fn string, args ...string) (fabric.TxResult, error)
}) func(user, fn string, args []string) ([]byte, error) {
	return func(user, fn string, args []string) ([]byte, error) {
		r, err := g.SubmitDemo(user, fn, args...)
		return r.Payload, err
	}
}

// attachPortal opens the state directory and wires the client portal. Without a state directory only the public
// pages are served; any other state error (wrong mode, wrong owner) aborts so secrets never sit in a loose directory.
func attachPortal(a *api, root string, gw gateway, ipfsStore store, ts timescale, pc portalConfig) error {
	st, err := openState(root)
	if errors.Is(err, os.ErrNotExist) {
		log.Printf("portal disabled: no state dir at %s (run scripts/showcase.sh start)", root)
		return nil
	}
	if err != nil {
		return err
	}
	p, err := newPortal(st, a, time.Now)
	if err != nil {
		return err
	}
	p.gw, p.ipfs, p.ts, p.cfg = gw, ipfsStore, ts, pc
	p.health = &netHealth{gw: gw, channel: envOr("PCBD_CHANNEL", "procurement")}
	p.bank = &bankClient{url: pc.BankURL, caFile: pc.BankCA, certFile: pc.OracleCert, keyFile: pc.OracleKey}
	a.web = p
	return nil
}
