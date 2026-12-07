package work

import (
	"cmp"
	"maps"
	"slices"

	"github.com/lookmanrays/purser/internal/kernel/projection"
)

func reduceWorkEvent(name string, keys []string) projection.Reducer {
	return func(p projection.Projection, data map[string]any, revision, _ int64) (projection.Projection, projection.Changes, error) {
		if err := validateWorkEvent(p, keys, data, revision); err != nil {
			return p, projection.Changes{}, err
		}
		edit := workEventEdit{Projection: p, revision: revision}
		edit.Records = slices.Clone(p.Records)
		if err := edit.apply(name, data); err != nil {
			return p, projection.Changes{}, err
		}
		return edit.Projection, edit.changes, nil
	}
}

// workEventEdit owns the copied record slice and clones each field map it updates.
type workEventEdit struct {
	projection.Projection
	changes  projection.Changes
	revision int64
}

func (e *workEventEdit) apply(name string, data map[string]any) error {
	id := data["id"].(string)
	commitment, _ := data["commitment"].(string)
	fields := maps.Clone(data)
	delete(fields, "id")
	delete(fields, "commitment")

	switch name {
	case "WorkCreated":
		fields["generation"], fields["state"], fields["candidate"] = int64(1), "open", nil
		if err := e.create(id, "WorkItem", commitment, fields); err != nil {
			return err
		}
		e.addChild(id, data["parent"].(string))
		return nil
	case "CoverageSet", "WorkSpecSet":
		return e.update(id, "WorkItem", fields)
	case "WorkAssigned":
		return e.assign(id, commitment, fields)
	case "ResultSubmitted":
		if err := e.create(id, "Result", commitment, fields); err != nil {
			return err
		}
		return e.update(data["work"].(string), "WorkItem", map[string]any{
			"candidate": data["candidate"], "state": "submitted", "result": id,
		})
	case "ObligationSet":
		fields["current_run"], fields["waiver"] = nil, nil
		if _, found := e.Record(id); found {
			return e.update(id, "Obligation", fields)
		}
		return e.create(id, "Obligation", commitment, fields)
	case "RunOpened":
		if err := e.create(id, "VerificationRun", commitment, fields); err != nil {
			return err
		}
		return e.update(data["obligation"].(string), "Obligation", map[string]any{"current_run": id})
	case "ObservationRecorded":
		run, _ := e.Record(data["run"].(string))
		if run.Fields["observer"] != data["observer"] {
			return invalidWorkEvent(e.revision, "observer does not match run")
		}
		return e.create(id, "Observation", commitment, fields)
	case "EvidenceRecorded":
		run, _ := e.Record(data["run"].(string))
		observation, _ := e.Record(data["observation"].(string))
		observer, ok := run.Fields["observer"].(string)
		if !ok || observation.Fields["run"] != data["run"] ||
			observation.Fields["observer"] != observer || run.Fields["verifier"] != data["verifier"] {
			return invalidWorkEvent(e.revision, "observation or verifier does not match run")
		}
		return e.create(id, "Evidence", commitment, fields)
	case "ObligationWaived":
		if err := e.create(id, "Waiver", commitment, fields); err != nil {
			return err
		}
		return e.update(data["obligation"].(string), "Obligation", map[string]any{"waiver": id})
	case "WorkAccepted":
		return e.update(id, "WorkItem", map[string]any{"accepted_outcome": data["outcome"]})
	case "WorkClosed":
		return e.update(id, "WorkItem", map[string]any{"state": "closed", "closed_outcome": data["outcome"]})
	case "WorkReopened":
		return e.update(id, "WorkItem", map[string]any{
			"state": data["state"], "closed_outcome": nil, "accepted_outcome": nil,
		})
	case "CommitmentSatisfied":
		return e.update(id, "Commitment", map[string]any{"state": "satisfied"})
	case "CommitmentReopened":
		return e.update(id, "Commitment", map[string]any{"state": "active"})
	default:
		return invalidWorkEvent(e.revision, "unknown work event "+name)
	}
}

func (e *workEventEdit) recordIndex(id string) (int, bool) {
	return slices.BinarySearchFunc(e.Records, id, func(r projection.Record, id string) int {
		return cmp.Compare(r.ID, id)
	})
}

func (e *workEventEdit) create(id, kind, commitment string, fields map[string]any) error {
	i, found := e.recordIndex(id)
	if found {
		return invalidWorkEvent(e.revision, "duplicate record "+id)
	}
	e.Records = slices.Insert(e.Records, i, projection.Record{
		ID: id, Kind: kind, Commitment: commitment, Changed: e.revision, Fields: fields,
	})
	e.changes.Records = append(e.changes.Records, id)
	return nil
}

func (e *workEventEdit) update(id, kind string, changes map[string]any) error {
	i, found := e.recordIndex(id)
	if !found || e.Records[i].Kind != kind {
		return invalidWorkEvent(e.revision, "missing "+kind+" "+id)
	}
	record := &e.Records[i]
	record.Fields = maps.Clone(record.Fields)
	maps.Copy(record.Fields, changes)
	record.Changed = e.revision
	e.changes.Records = append(e.changes.Records, id)
	return nil
}

func (e *workEventEdit) addChild(child, parent string) {
	edge := projection.Edge{Kind: "child_of", FromID: child, ToID: parent, Changed: e.revision}
	e.Edges = append(slices.Clone(e.Edges), edge)
	slices.SortFunc(e.Edges, func(a, b projection.Edge) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.FromID, b.FromID), cmp.Compare(a.ToID, b.ToID))
	})
	e.changes.Edges = append(e.changes.Edges, edge)
}
