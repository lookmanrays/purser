package gate

import (
	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/store"
)

const authorizeEffect = "effect.authorize"

// Redelivery reads the receipt an exact retry would get, without appending
// (reference gate.redelivery). P1-08g.
func (g *Gate) Redelivery(b Binding, raw []byte) (r projection.Receipt, ok bool, err error) {
	if err := authenticate(b); err != nil {
		return projection.Receipt{}, false, err
	}
	p, err := ParseProposal(raw)
	if err != nil {
		return projection.Receipt{}, false, err
	}
	digest, err := RequestDigest(b, p)
	if err != nil {
		return projection.Receipt{}, false, err
	}
	if g.opts.Store == nil {
		return projection.Receipt{}, false, &codec.Error{Code: "unavailable", Detail: "no admission store"}
	}
	snap, err := g.opts.Store.Snapshot(nil)
	if err != nil {
		return projection.Receipt{}, false, err
	}
	return g.redeliver(snap, b, p, digest)
}

// AuthorizeAttempt admits a sole effect.authorize proposal; release is true only
// for the call that committed it (reference gate.authorize_attempt). P1-08g.
func (g *Gate) AuthorizeAttempt(b Binding, raw []byte) (r projection.Receipt, release bool, err error) {
	return g.admit(b, raw, true)
}

func (g *Gate) redeliver(s store.Snapshot, b Binding, p Proposal, digest string) (projection.Receipt, bool, error) {
	old, found := s.Projection.Receipt(b.ActorID, p.ProposalID)
	if !found {
		return projection.Receipt{}, false, nil
	}
	switch {
	case old.Digest != digest:
		return projection.Receipt{}, false, &codec.Error{Code: "id_conflict", Revision: old.Revision, Detail: "proposal ID already bound to a different digest"}
	case !inScope(b, p.Commitment) && old.Code != "forbidden":
		return projection.Receipt{}, false, &codec.Error{Code: "unauthenticated", Detail: "binding cannot redeliver receipt outside its scope"}
	}
	if err := g.checkPriorAccess(s, old, p, b); err != nil {
		return projection.Receipt{}, false, err
	}
	return old, true, nil
}
