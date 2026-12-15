package work

import (
	"reflect"
	"slices"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/impact"
	"github.com/lookmanrays/purser/internal/kernel/projection"
)

func supportUpdateData(change *impact.Transition) map[string]any {
	supports := make(map[string]any, len(change.Supports))
	for id, outcome := range change.Supports {
		supports[id] = outcome
	}
	causes := make([]any, len(change.Causes))
	for i, cause := range change.Causes {
		causes[i] = cause
	}
	return map[string]any{
		"id": change.ID, "commitment": change.Commitment, "state": change.State,
		"generation": change.Generation, "supports": supports, "causes": causes,
	}
}

func reduceWorkSupportUpdated(p projection.Projection, data map[string]any, revision, _ int64) (projection.Projection, projection.Changes, error) {
	id, scope := text(data, "id"), text(data, "commitment")
	row, _ := p.Record(id)
	commitment, _ := p.Record(scope)
	if !codec.ValidID(id) || !codec.ValidID(scope) || row.Kind != "WorkItem" ||
		row.Commitment != scope || commitment.Kind != "Commitment" || commitment.Commitment != scope {
		return p, projection.Changes{}, invalidWorkEvent(revision, "invalid support update target "+id)
	}
	change := impact.New(p).Transition(id)
	if change == nil || !reflect.DeepEqual(data, supportUpdateData(change)) {
		return p, projection.Changes{}, invalidWorkEvent(revision, "support update differs from transition for "+id)
	}

	fields := map[string]any{"state": change.State, "generation": change.Generation, "causes": data["causes"]}
	if text(row.Fields, "assignment") == "" {
		fields["structural_supports"] = data["supports"]
	}
	if row.Fields["state"] != change.State || row.Fields["generation"] != change.Generation {
		fields["closed_outcome"], fields["accepted_outcome"] = nil, nil
	}
	edit := workEventEdit{Projection: p, revision: revision}
	edit.Records = slices.Clone(p.Records)
	if err := edit.update(id, "WorkItem", fields); err != nil {
		return p, projection.Changes{}, err
	}
	return edit.Projection, edit.changes, nil
}
