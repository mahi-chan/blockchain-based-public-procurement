package main

import (
	"encoding/hex"
	"path/filepath"

	"pcbd/internal/sealed"
)

// Custodial secrets (bid salts, the estimate salt) live under secrets/<org>-<user> (bidders and the TEC chair) or
// secrets/<org> (organisation-wide, e.g. the PE's estimate); the sealed package enforces 0700/0600 and refuses to overwrite.
func (p *portal) secretDir(parts ...string) (string, error) {
	return p.st.path(append([]string{"secrets"}, parts...)...)
}

// secretFile mirrors sealed's file naming so a bid whose submission the chain refused can be forgotten again.
func secretFile(dir, tender, bidder string) string {
	return filepath.Join(dir, hex.EncodeToString([]byte(tender))+"-"+hex.EncodeToString([]byte(bidder))+".json")
}

func identityDir(identity string) string { return username(identity) }

func (p *portal) loadSecret(identity, tender, bidder string) (sealed.Secret, error) {
	dir, err := p.secretDir(identityDir(identity))
	if err != nil {
		return sealed.Secret{}, err
	}
	return sealed.LoadSecret(dir, tender, bidder)
}
