package gate

import (
	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/store"
)

// PriorAccess is implemented by operators whose receipts a binding may
// redeliver only if it could act on the op as of the receipt's revision
// (the reference's prior_access for work, decision and effect operators). P1-04a.
type PriorAccess interface {
	PriorAccess(at store.Snapshot, op map[string]any, b Binding) bool
}

// PriorSnapshot is the Store snapshot exposed to operators for prior-access checks.
type PriorSnapshot = store.Snapshot

func (g *Gate) checkPriorAccess(at store.Snapshot, receipt projection.Receipt, p Proposal, b Binding) error {
	switch receipt.Code {
	case "bad_revision", "invalid_op", "unknown_op", "forbidden", "not_found":
		return nil
	}
	for _, entry := range p.Ops {
		op, _ := entry.(map[string]any)
		name, _ := op["op"].(string)
		g.mu.RLock()
		check, ok := g.ops[name].(PriorAccess)
		g.mu.RUnlock()
		if !ok {
			continue
		}
		if at.Revision != receipt.Revision {
			history, err := g.opts.Store.Snapshot(&receipt.Revision)
			if err != nil {
				return err
			}
			at = history
		}
		if !check.PriorAccess(at, op, b) {
			return &codec.Error{Code: "unauthenticated", Detail: "binding lacks prior access"}
		}
	}
	return nil
}
