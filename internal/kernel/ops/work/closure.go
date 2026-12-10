package work

import (
	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/view"
)

// Registered by P1-05.
const (
	OpWorkClose  = "work.close"
	OpWorkAccept = "work.accept"
)

type closureOperator struct{ operator }

func (o closureOperator) Apply(t gate.Tentative, op map[string]any, reads *gate.ReadSet) (gate.Outcome, error) {
	if !o.valid(op) {
		return reject("invalid_op")
	}
	if !o.bound(op, t.Binding) {
		return reject("forbidden")
	}
	a := workAdmission{Tentative: t, op: op}
	refs := a.references()
	if code := a.authorize(o.name, refs); code != "" {
		return reject(code)
	}

	a.recordReads(o.name, refs, reads)
	id := text(op, "id")
	commitment := a.get(t.Commitment, "Commitment")
	if commitment == nil {
		return reject("not_found")
	}
	var v *view.View
	if a.get(id, "WorkItem") != nil {
		v = view.New(t.Projection)
		for _, ref := range v.Reads(id) {
			reads.Record(ref)
		}
	}
	if commitment["state"] != "active" && commitment["state"] != "satisfied" {
		return reject("invalid_transition")
	}
	if v == nil {
		return reject("not_found")
	}
	root := commitment["root"] == id
	accept := o.name == OpWorkAccept
	if accept && !root {
		return reject("forbidden")
	}
	outcome, err := v.Outcome(id)
	if err != nil {
		return gate.Outcome{}, err
	}
	if outcome == "" || root && !accept {
		return gate.Outcome{Rejection: workRejection("closure_blocked", id, v.Reasons(id, t.At))}, nil
	}
	if v.Closed(id) {
		return reject("already_decided")
	}
	if accept && op["outcome"] != outcome {
		return reject("outcome_mismatch")
	}
	if digests := v.Artifacts(id); len(digests) != 0 {
		if err := a.verifyArtifacts(digests...); err != nil {
			return gate.Outcome{}, err
		}
	}

	data := map[string]any{"id": id, "outcome": outcome}
	if !accept {
		return o.emit(data)
	}
	return gate.Outcome{Events: []codec.EventSpec{
		{Type: "WorkAccepted", EventVersion: 1, Data: map[string]any{
			"id": id, "outcome": outcome, "principal": t.Binding.ActorID,
		}},
		{Type: o.event, EventVersion: 1, Data: data},
		{Type: "CommitmentSatisfied", EventVersion: 1, Data: map[string]any{"id": t.Commitment}},
	}}, nil
}

func workRejection(code, id string, reasons []view.Reason) *gate.Rejection {
	details := make([]any, len(reasons))
	for i, reason := range reasons {
		refs := make([]any, len(reason.Refs))
		for j, ref := range reason.Refs {
			refs[j] = ref
		}
		details[i] = map[string]any{"code": reason.Code, "refs": refs}
	}
	return &gate.Rejection{Code: code, Details: map[string]any{"work": id, "reasons": details}}
}
