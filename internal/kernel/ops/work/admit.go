package work

import (
	"maps"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/impact"
)

type workAdmission struct {
	gate.Tentative
	op    map[string]any
	graph *impact.Graph
}

func (a workAdmission) get(id, kind string) map[string]any {
	row, _ := a.Projection.Record(id)
	if row.Kind != kind || row.Commitment != a.Commitment {
		return nil
	}
	return row.Fields
}

func reject(code string) (gate.Outcome, error) {
	return gate.Outcome{Rejection: &gate.Rejection{Code: code}}, nil
}

func (o operator) emit(data map[string]any) (gate.Outcome, error) {
	return gate.Outcome{Events: []codec.EventSpec{{Type: o.event, EventVersion: 1, Data: data}}}, nil
}

func (o operator) Apply(t gate.Tentative, op map[string]any, reads *gate.ReadSet) (gate.Outcome, error) {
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

	children := a.recordReads(o.name, refs, reads)
	commitment := a.get(t.Commitment, "Commitment")
	if commitment == nil {
		return reject("not_found")
	}
	if o.name != OpWorkSpec && commitment["state"] != "active" && commitment["state"] != "satisfied" {
		return reject("invalid_transition")
	}
	id := text(op, "id")
	prior, exists := t.Projection.Record(id)
	switch o.name {
	case OpWorkSpec, OpWorkCoverage, OpObligationSet, OpAssignmentDispatch:
	default:
		if exists {
			return reject("id_exists")
		}
	}

	data := maps.Clone(op)
	delete(data, "op")
	data["commitment"] = t.Commitment
	switch o.name {
	case OpWorkCreate:
		if a.get(text(op, "parent"), "WorkItem") == nil {
			return reject("not_found")
		}
	case OpWorkCoverage:
		if a.get(id, "WorkItem") == nil {
			return reject("not_found")
		}
		if number(op, "k") > int64(len(children)) {
			return reject("invalid_op")
		}
		data = map[string]any{"id": id, "coverage": map[string]any{"kind": op["kind"], "k": op["k"]}}
	case OpWorkSpec:
		target := a.get(id, "WorkItem")
		if target == nil {
			return reject("not_found")
		}
		if target["state"] == "closed" {
			return reject("invalid_transition")
		}
		delete(data, "commitment")
	case OpWorkAssign:
		target := a.get(text(op, "work"), "WorkItem")
		if target == nil {
			return reject("not_found")
		}
		if rejection := a.checkSupport(text(op, "work"), true); rejection != nil {
			return gate.Outcome{Rejection: rejection}, nil
		}
		generation := number(target, "generation")
		if target["assignment"] != nil {
			generation++
		}
		data["generation"] = generation
	case OpAssignmentDispatch, OpResultSubmit:
		assignmentID := text(op, "assignment")
		if o.name == OpAssignmentDispatch {
			assignmentID = id
		}
		assignment := a.get(assignmentID, "Assignment")
		workID := text(assignment, "work")
		target := a.get(workID, "WorkItem")
		if target == nil {
			return reject("not_found")
		}
		if target["assignment"] != assignmentID || target["result"] != nil {
			return reject("invalid_transition")
		}
		if rejection := a.checkSupport(workID, false); rejection != nil {
			return gate.Outcome{Rejection: rejection}, nil
		}
		if o.name == OpAssignmentDispatch {
			if commitment["state"] != "active" {
				return reject("invalid_transition")
			}
			// The receipt itself is the cutoff for the local callback.
			return gate.Outcome{}, nil
		}
		candidate := op["candidate"].(map[string]any)
		if candidate["kind"] == "artifact.bytes" {
			if err := a.verifyArtifacts(text(candidate, "digest")); err != nil {
				return gate.Outcome{}, err
			}
		}
		data["work"], data["generation"], data["producer"] = assignment["work"], assignment["generation"], t.Binding.ActorID
	case OpObligationSet:
		if a.get(text(op, "work"), "WorkItem") == nil {
			return reject("not_found")
		}
		if exists && prior.Kind != "Obligation" {
			return reject("id_exists")
		}
		if exists && prior.Fields["work"] != op["work"] || number(op, "version") != number(prior.Fields, "version")+1 {
			return reject("invalid_transition")
		}
		if c := t.Binding.Criterion; t.Binding.Role == "verifier" {
			if _, err := a.stageArtifacts(c.Definition, c.Environment); err != nil {
				return gate.Outcome{}, err
			}
		}
	case OpRunOpen, OpObligationWaive:
		return a.applyCriterion(o, data)
	case OpObservationRecord, OpEvidenceRecord:
		return a.applyVerification(o, data)
	}
	return o.emit(data)
}
