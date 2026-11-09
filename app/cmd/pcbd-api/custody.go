package main

import "pcbd/internal/sealed"

// Custodial secrets (bid salts, the estimate salt) live under secrets/<org>-<user> (bidders and the TEC chair) or
// secrets/<org> (organisation-wide, e.g. the PE's estimate); the sealed package enforces 0700/0600 and refuses to overwrite.
func (p *portal) secretDir(parts ...string) (string, error) {
	return p.st.path(append([]string{"secrets"}, parts...)...)
}

func identityDir(identity string) string { return username(identity) }

func (p *portal) loadSecret(identity, tender, bidder string) (sealed.Secret, error) {
	dir, err := p.secretDir(identityDir(identity))
	if err != nil {
		return sealed.Secret{}, err
	}
	return sealed.LoadSecret(dir, tender, bidder)
}
