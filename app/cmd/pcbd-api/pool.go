package main

import (
	"errors"
	"fmt"
	"sync"

	"pcbd/internal/fabric"
)

// evaluator is the read-only part of a gateway session.
type evaluator interface {
	Evaluate(fn string, args ...string) ([]byte, error)
}

// gateway is the custodial Fabric gateway of the portal: one session per roster identity, signing with the keys the
// demonstration server holds (spec section 10.4). Admin returns a read-only qscc session of a peer organisation.
type gateway interface {
	Evaluate(identity, fn string, args ...string) ([]byte, error)
	Submit(identity, fn string, args ...string) (fabric.TxResult, error)
	Attribute(identity, name string) (string, error)
	Admin(org string) (evaluator, error)
}

// store is IPFS as the portal uses it (satisfied by ipfs.Kubo).
type store interface {
	Add([]byte) (string, error)
	Cat(string) ([]byte, error)
}

const (
	maxSessions = 40 // roster (19) + admins (6) + headroom; identities are validated, so this is a backstop
	qscc        = "qscc"
)

var errNotServed = errors.New("identity not served by this portal")

type poolEntry struct {
	mu sync.Mutex // held while connecting, so a slow peer blocks only callers of the same identity
	s  *fabric.Session
}

type pool struct {
	base   fabric.Config
	mu     sync.Mutex
	closed bool
	sess   map[string]*poolEntry
}

func newPool(base fabric.Config) *pool { return &pool{base: base, sess: map[string]*poolEntry{}} }

var errPoolClosed = errors.New("gateway pool is closed")

// session returns the cached session for identity on chaincode cc, connecting on first use.
func (p *pool) session(identity, cc string) (*fabric.Session, error) {
	key := identity + "@" + cc
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errPoolClosed
	}
	e, ok := p.sess[key]
	if !ok {
		if len(p.sess) >= maxSessions {
			p.mu.Unlock()
			return nil, errors.New("too many gateway sessions")
		}
		e = &poolEntry{}
		p.sess[key] = e
	}
	p.mu.Unlock()

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.s != nil {
		return e.s, nil
	}
	cfg := p.base
	cfg.User = identity
	if cc != "" {
		cfg.Chaincode = cc
	}
	s, err := fabric.ConnectConfig(cfg)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		if p.sess[key] == e {
			delete(p.sess, key) // a failed connect is retried, and does not use up a slot
		}
		return nil, err
	}
	if p.closed {
		s.Close()
		return nil, errPoolClosed
	}
	e.s = s
	return s, nil
}

func (p *pool) served(identity string) (*fabric.Session, error) {
	if _, ok := rosterByIdentity(identity); !ok {
		return nil, errNotServed
	}
	return p.session(identity, "")
}

func (p *pool) Evaluate(identity, fn string, args ...string) ([]byte, error) {
	s, err := p.served(identity)
	if err != nil {
		return nil, err
	}
	return s.Evaluate(fn, args...)
}

func (p *pool) Submit(identity, fn string, args ...string) (fabric.TxResult, error) {
	s, err := p.served(identity)
	if err != nil {
		return fabric.TxResult{}, err
	}
	return s.SubmitTx(fn, args...)
}

func (p *pool) Attribute(identity, name string) (string, error) {
	s, err := p.served(identity)
	if err != nil {
		return "", err
	}
	v, ok := s.Identity().Attribute(name)
	if !ok {
		return "", fmt.Errorf("certificate of %s has no attribute %q", identity, name)
	}
	return v, nil
}

// Admin opens <org>/Admin on qscc (block heights for the System page); only peer organisations have one.
func (p *pool) Admin(org string) (evaluator, error) {
	if o, ok := fabric.Orgs[org]; !ok || o.PeerEndpoint == "" {
		return nil, errNotServed
	}
	return p.session(org+"/Admin", qscc)
}

// SubmitDemo serves --demo-actors only: any well-formed org/user identity, not just the roster.
func (p *pool) SubmitDemo(identity, fn string, args ...string) (fabric.TxResult, error) {
	if _, _, err := fabric.ParseIdentity(identity); err != nil {
		return fabric.TxResult{}, err
	}
	s, err := p.session(identity, "")
	if err != nil {
		return fabric.TxResult{}, err
	}
	return s.SubmitTx(fn, args...)
}

func (p *pool) Close() {
	p.mu.Lock()
	p.closed = true
	entries := p.sess
	p.sess = map[string]*poolEntry{}
	p.mu.Unlock()
	for _, e := range entries {
		e.mu.Lock()
		if e.s != nil {
			e.s.Close()
			e.s = nil
		}
		e.mu.Unlock()
	}
}
