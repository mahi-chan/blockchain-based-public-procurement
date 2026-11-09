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
	"sync"
	"time"

	"pcbd/internal/fabric"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "pcbd-api:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("pcbd-api", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:8090", "listen address")
	public := fs.Bool("public", false, "allow a non-loopback --listen address")
	network := fs.String("network", "./network", "network directory with organizations/")
	as := fs.String("as", "civil/public", "identity for reads (the civil observer peer)")
	demo := fs.Bool("demo-actors", false, "enable POST /api/tx/{fn} (server holds user keys; loopback only)")
	if err := fs.Parse(args); err != nil {
		return err
	}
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

	a := &api{led: s, idx: map[string]string{}}
	if *demo {
		log.Println("WARNING: --demo-actors holds user private keys in this process; demo use only, never production")
		a.tx = newTxRunner(cfg)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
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
	go func() { <-ctx.Done(); _ = srv.Shutdown(context.Background()) }()
	log.Printf("portal on http://%s/", *listen)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// follow replays all chaincode events from block 0 into the tender index and keeps following,
// reconnecting with a pause; the index is rebuilt on restart (the ledger stays the source of truth).
func (a *api) follow(ctx context.Context, s *fabric.Session) {
	for ctx.Err() == nil {
		ch, err := s.Events(ctx, 0)
		if err != nil {
			log.Println("events:", fabric.ErrorMessage(err))
		} else {
			for ev := range ch {
				a.track(ev.EventName, ev.Payload)
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
			// Replaying from 0 on reconnect is idempotent: track only overwrites last-event names.
		}
	}
}

// newTxRunner returns a submitter that opens (and caches) one gateway session per "org/user".
func newTxRunner(base fabric.Config) func(user, fn string, args []string) ([]byte, error) {
	var mu sync.Mutex
	sessions := map[string]*fabric.Session{}
	return func(user, fn string, args []string) ([]byte, error) {
		mu.Lock()
		s, ok := sessions[user]
		if !ok {
			cfg := base
			cfg.User = user
			var err error
			if s, err = fabric.ConnectConfig(cfg); err != nil {
				mu.Unlock()
				return nil, err
			}
			sessions[user] = s
		}
		mu.Unlock()
		return s.Submit(fn, args...)
	}
}
