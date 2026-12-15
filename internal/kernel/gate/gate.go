package gate

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/store"
)

// Gate coordinates admission within a Store write transaction.
type Gate struct {
	opts Options
	mu   sync.RWMutex
	ops  map[string]Operator
}

// New constructs a Gate over the configured Store.
func New(opts Options) *Gate {
	if opts.Clock == nil {
		opts.Clock = time.Now
	}
	return &Gate{opts: opts, ops: make(map[string]Operator)}
}

// Register installs an operator under its unique name.
func (g *Gate) Register(op Operator) error {
	if op == nil {
		return errors.New("nil operator")
	}
	name := op.Name()
	g.mu.Lock()
	defer g.mu.Unlock()
	if name == "" || g.ops[name] != nil {
		return fmt.Errorf("empty or already registered operator name %q", name)
	}
	g.ops[name] = op
	return nil
}

func (g *Gate) operator(name string) Operator {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.ops[name]
}

type admission struct {
	gate     *Gate
	proposal Proposal
	digest   string
	details  map[string]any
}

const principal = "principal:local"

func authenticate(b Binding) error {
	if b.ActorID == "" || b.Role == "" || b.PrincipalID != principal ||
		(b.Role == "principal") != (b.ActorID == principal) ||
		b.Commitment != nil && !codec.ValidID(*b.Commitment) ||
		b.Assignment != nil && !codec.ValidID(*b.Assignment) ||
		len(b.Attachments) != 0 ||
		b.Witness != nil && (b.Role != "observer" || !ValidCandidate(b.Witness.Candidate) ||
			!validProofBytes(b.Witness.Definition, b.Witness.Environment, b.Witness.Artifact)) ||
		b.Criterion != nil && (b.Role != "verifier" || !codec.ValidID(b.Criterion.Work) ||
			!validProofBytes(b.Criterion.Definition, b.Criterion.Environment)) ||
		b.Premise != nil && (b.Role != "observer" || len(b.Premise.Artifact) == 0 ||
			!validProofBytes(b.Premise.Artifact) || b.Witness != nil || b.Criterion != nil ||
			b.GitPreparation != nil || b.GitObservation != nil) ||
		!validGitProofs(b) {
		return &codec.Error{Code: "unauthenticated", Detail: "invalid trusted binding"}
	}
	return nil
}

func validProofBytes(fields ...[]byte) bool {
	return !slices.ContainsFunc(fields, func(field []byte) bool {
		return len(field) > MaxProofBytes
	})
}

func inScope(b Binding, commitment string) bool {
	if b.Commitment == nil {
		return b.Role == "principal"
	}
	return *b.Commitment == commitment
}

// Admit returns a receipt only after the Store has committed its batch.
func (g *Gate) Admit(b Binding, raw []byte) (projection.Receipt, error) {
	r, _, err := g.admit(b, raw, false)
	return r, err
}

func (g *Gate) admit(b Binding, raw []byte, cutoff bool) (projection.Receipt, bool, error) {
	if err := authenticate(b); err != nil {
		return projection.Receipt{}, false, err
	}
	b, err := freezeGitProofs(b)
	if err != nil {
		return projection.Receipt{}, false, err
	}
	if b.Premise != nil {
		b.Premise = &Premise{Artifact: slices.Clone(b.Premise.Artifact)}
	}
	p, err := ParseProposal(raw)
	if err != nil {
		return projection.Receipt{}, false, err
	}
	if cutoff {
		op, _ := p.Ops[0].(map[string]any)
		if len(p.Ops) != 1 || op["op"] != authorizeEffect {
			return projection.Receipt{}, false, &codec.Error{Code: "invalid_input", Detail: "expected a sole effect.authorize operation"}
		}
	}
	digest, err := RequestDigest(b, p)
	if err != nil {
		return projection.Receipt{}, false, err
	}
	if g.opts.Store == nil {
		return projection.Receipt{}, false, &codec.Error{Code: "unavailable", Detail: "no admission store"}
	}
	a := admission{gate: g, proposal: p, digest: digest, details: map[string]any{}}
	snap, committed, err := g.opts.Store.Transact(b.ActorID, p.ProposalID, g.opts.Clock, func(s store.Snapshot, at time.Time) ([]codec.EventSpec, error) {
		if _, found, err := g.redeliver(s, b, p, digest); found || err != nil {
			return nil, err
		}
		t := Tentative{
			Projection: s.Projection, Revision: s.Revision, At: at, Binding: b,
			Commitment: p.Commitment, Artifacts: g.opts.Artifacts, OpCount: len(p.Ops),
		}
		out, err := g.evaluate(t, &a, store.TrustedHead{Revision: s.Revision, Hash: s.HeadHash})
		if err != nil {
			return nil, err
		}
		events, disposition, code, details := out.Events, "admitted", "ok", a.details
		switch {
		case out.Rejection != nil:
			events, disposition, code, details = nil, "rejected", out.Rejection.Code, out.Rejection.Details
		case out.Pending != nil:
			events = append(events, out.Pending.Events...)
			disposition, code = "pending", "needs_principal"
			details = map[string]any{"approval_id": out.Pending.ApprovalID}
		}
		return append(events, receiptEvent(b.ActorID, p.ProposalID, digest, disposition, code, details)), nil
	})
	if err != nil {
		if e, ok := errors.AsType[*codec.Error](err); ok {
			switch e.Code {
			case "unavailable", "integrity_error", "id_conflict", "unauthenticated":
				return projection.Receipt{}, false, err
			}
		}
		return projection.Receipt{}, false, fmt.Errorf("%w: %w", &codec.Error{Code: "integrity_error", Detail: "admission transaction"}, err)
	}
	r, _ := snap.Projection.Receipt(b.ActorID, p.ProposalID)
	return r, cutoff && len(committed) != 0 && r.Disposition == "admitted", nil
}

func event(kind string, data map[string]any) codec.EventSpec {
	return codec.EventSpec{Type: kind, EventVersion: 1, Data: data}
}

func receiptEvent(actor, id, digest, disposition, code string, details map[string]any) codec.EventSpec {
	if details == nil {
		details = map[string]any{}
	}
	return event("ProposalReceipted", map[string]any{
		"actor_id": actor, "proposal_id": id, "digest": digest,
		"disposition": disposition, "code": code, "details": details,
	})
}

func reject(code string) Outcome { return Outcome{Rejection: &Rejection{Code: code}} }

func (g *Gate) evaluate(t Tentative, a *admission, head store.TrustedHead) (Outcome, error) {
	p := a.proposal
	switch {
	case p.BaseRevision < 0 || p.BaseRevision > t.Revision:
		return reject("bad_revision"), nil
	case p.BaseRevision != 0 && p.BaseRevision != t.Revision:
		base, err := g.opts.Store.Snapshot(&p.BaseRevision)
		if err != nil {
			if e, ok := errors.AsType[*codec.Error](err); ok && e.Code == "bad_revision" {
				return reject("bad_revision"), nil
			}
			return Outcome{}, err
		}
		t.Base = &base.Projection
	}
	if !inScope(t.Binding, t.Commitment) {
		return reject("forbidden"), nil
	}
	reads := ReadSet{base: p.BaseRevision}
	ops := make([]Operator, len(p.Ops))
	// Validate and collect reads on the same committed snapshot for every op.
	for i, entry := range p.Ops {
		op, _ := entry.(map[string]any)
		name, ok := op["op"].(string)
		if !ok {
			return reject("invalid_op"), nil
		}
		if (name == authorizeEffect || name == "grant.request") && t.OpCount != 1 {
			return reject("invalid_op"), nil
		}
		impl := g.operator(name)
		if impl == nil {
			return reject("unknown_op"), nil
		}
		if m, ok := impl.(m1Operator); ok {
			if code := m.validate(t, op, len(p.Ops), &reads); code != "" {
				return reject(code), nil
			}
			m.request = a
			impl = m
		} else {
			start := t
			if t.Artifacts != nil {
				start.Artifacts = &validationArtifacts{store: t.Artifacts}
			}
			before := reads.recorded
			// This call collects reads. Apply results and errors belong to the
			// last phase, except for rejections before the operator reads.
			out, _ := impl.Apply(start, op, &reads)
			if out.Rejection != nil && reads.recorded == before {
				return Outcome{Rejection: out.Rejection}, nil
			}
			if out.Hold != nil {
				for _, id := range out.Hold.Reads {
					reads.Record(id)
				}
			}
		}
		ops[i] = impl
	}

	maskForeign := t.Binding.Role != "principal" || ops[0].Name() == answerApproval
	rejection, err := reads.rejection(t, maskForeign, g.opts.Store, head)
	if rejection != nil || err != nil {
		return Outcome{Rejection: rejection}, err
	}

	// Apply in order after conflicts, without adding tentative reads to the proposal.
	var result Outcome
	var scratch ReadSet
	for i, impl := range ops {
		out, err := impl.Apply(t, p.Ops[i].(map[string]any), &scratch)
		if err != nil || out.Rejection != nil {
			return out, err
		}
		if (out.Pending != nil || out.Hold != nil) && t.OpCount != 1 {
			return reject("invalid_op"), nil
		}
		if out.Hold != nil {
			return a.hold(t, *out.Hold), nil
		}
		result.Pending = out.Pending
		result.Events = append(result.Events, out.Events...)
		if i+1 < len(ops) {
			if err := g.preview(&t, out.Events); err != nil {
				return Outcome{}, err
			}
		}
	}
	return result, nil
}

func (g *Gate) preview(t *Tentative, events []codec.EventSpec) error {
	for _, spec := range events {
		t.Revision++
		raw, err := codec.Encode(spec.Data)
		if err != nil {
			return fmt.Errorf("%w: %w", &codec.Error{Code: "integrity_error", Revision: t.Revision, Detail: "encode tentative event data"}, err)
		}
		data, err := codec.DecodeObject(raw)
		if err != nil {
			return err
		}
		e := codec.Event{Type: spec.Type, EventVersion: spec.EventVersion, Data: data,
			Revision: t.Revision, BatchStart: t.Revision, BatchSize: 1}
		t.Projection, _, err = g.opts.Store.Registry().Apply(t.Projection, e)
		if err != nil {
			return err
		}
	}
	return nil
}
