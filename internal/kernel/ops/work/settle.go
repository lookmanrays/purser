package work

import (
	"fmt"
	"slices"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/view"
)

type workOperator interface {
	gate.Operator
	gate.PriorAccess
}

type settlingOperator struct {
	workOperator
	reg *projection.Registry
}

func (o settlingOperator) Apply(t gate.Tentative, op map[string]any, reads *gate.ReadSet) (gate.Outcome, error) {
	out, err := o.workOperator.Apply(t, op, reads)
	if err != nil || len(out.Events) == 0 {
		return out, err
	}
	out.Events, err = Settle(o.reg, t, out.Events)
	return out, err
}

// Settle applies events tentatively, then appends reopening and support events
// until the commitment's closure and acquired support outcomes stabilize.
func Settle(reg *projection.Registry, t gate.Tentative, events []codec.EventSpec) ([]codec.EventSpec, error) {
	for _, spec := range events {
		if err := applyTentativeEvent(reg, &t, spec); err != nil {
			return nil, err
		}
	}
	settled := slices.Clone(events)
	emit := func(spec codec.EventSpec) error {
		if err := applyTentativeEvent(reg, &t, spec); err != nil {
			return err
		}
		settled = append(settled, spec)
		return nil
	}

	for {
		current := view.New(t.Projection)
		var reopened bool
		for _, row := range t.Projection.Records {
			if row.Commitment != t.Commitment || row.Kind != "WorkItem" ||
				row.Fields["state"] != "closed" || current.Closed(row.ID) {
				continue
			}
			state := reopenedState(row.Fields)
			if err := emit(codec.EventSpec{Type: "WorkReopened", EventVersion: 1,
				Data: map[string]any{"id": row.ID, "state": state}}); err != nil {
				return nil, err
			}
			reopened = true
		}
		if reopened {
			continue
		}

		// Recompute closure after each support transition. A later work item
		// may depend on the qualifying closure of the one just updated.
		if change := nextSupportUpdate(t.Projection, t.Commitment, current); change != nil {
			if err := emit(codec.EventSpec{Type: "WorkSupportUpdated", EventVersion: 1, Data: change}); err != nil {
				return nil, err
			}
			continue
		}

		commitment, _ := t.Projection.Record(t.Commitment)
		if commitment.Kind == "Commitment" && commitment.Fields["state"] == "satisfied" &&
			!current.Closed(text(commitment.Fields, "root")) {
			if err := emit(codec.EventSpec{Type: "CommitmentReopened", EventVersion: 1,
				Data: map[string]any{"id": t.Commitment}}); err != nil {
				return nil, err
			}
		}
		return settled, nil
	}
}

func reopenedState(fields map[string]any) string {
	switch {
	case fields["candidate"] != nil:
		return "submitted"
	case text(fields, "assignment") != "":
		return "assigned"
	default:
		return "open"
	}
}

func nextSupportUpdate(p projection.Projection, commitment string, current *view.View) map[string]any {
	graph := current.Graph()
	for _, row := range p.Records {
		if row.Commitment == commitment && row.Kind == "WorkItem" {
			if change := graph.Transition(row.ID); change != nil {
				return supportUpdateData(change)
			}
		}
	}
	return nil
}

func applyTentativeEvent(reg *projection.Registry, t *gate.Tentative, spec codec.EventSpec) error {
	revision := t.Revision + 1
	// Use the same canonical field types as the gate preview and store replay.
	raw, err := codec.Encode(spec.Data)
	if err != nil {
		return fmt.Errorf("%w: %w", invalidWorkEvent(revision, "encode tentative "+spec.Type), err)
	}
	data, err := codec.DecodeObject(raw)
	if err != nil {
		return fmt.Errorf("%w: %w", invalidWorkEvent(revision, "decode tentative "+spec.Type), err)
	}
	next, _, err := reg.Apply(t.Projection, codec.Event{
		Type: spec.Type, EventVersion: spec.EventVersion, Data: data,
		Revision: revision, BatchStart: revision, BatchSize: 1,
	})
	if err != nil {
		return err
	}
	t.Projection, t.Revision = next, revision
	return nil
}
