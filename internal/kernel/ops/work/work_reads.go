package work

import (
	"github.com/lookmanrays/purser/internal/kernel/artifacts"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/projection"
)

func (a workAdmission) references() []string {
	ids := []string{text(a.op, "id")}
	for field := range linkKinds {
		if id := text(a.op, field); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// authorize checks the caller and masks direct foreign references before declaring any read.
func (a workAdmission) authorize(name string, refs []string) string {
	for _, id := range refs {
		if row, exists := a.Projection.Record(id); exists && row.Commitment != a.Commitment {
			return "not_found"
		}
	}
	b := a.Binding
	if name == OpObligationSet && b.Role == "verifier" {
		c := b.Criterion
		_, exists := a.Projection.Record(text(a.op, "id"))
		if exists || number(a.op, "version") != 1 || c.Work != a.op["work"] || c.Observer != a.op["observer"] ||
			artifacts.Digest(c.Definition) != a.op["definition_sha256"] || artifacts.Digest(c.Environment) != a.op["environment_sha256"] {
			return "forbidden"
		}
	}
	if b.Role == "executor" {
		assignment, _ := a.Projection.Record(*b.Assignment)
		if assignment.Commitment != a.Commitment || !currentExecutor(assignment, b.ActorID) {
			return "forbidden"
		}
		if name == OpWorkCreate {
			parent := a.get(text(a.op, "parent"), "WorkItem")
			if assignment.Fields["work"] != a.op["parent"] || parent["state"] == "closed" {
				return "forbidden"
			}
		}
	}
	return ""
}

// recordReads declares every dependency before Apply checks lifecycle state.
func (a workAdmission) recordReads(name string, refs []string, reads *gate.ReadSet) []projection.Edge {
	reads.Record(a.Commitment)
	if a.Binding.Assignment != nil {
		refs = append(refs, *a.Binding.Assignment)
	}
	for _, id := range refs {
		reads.Record(id)
		if name != OpObservationRecord && name != OpEvidenceRecord && name != OpWorkSpec {
			row, _ := a.Projection.Record(id)
			for _, field := range []string{"work", "assignment", "result"} {
				if linked := text(row.Fields, field); linked != "" {
					reads.Record(linked)
				}
			}
		}
	}
	if name != OpWorkCoverage {
		return nil
	}
	children := a.Projection.EdgesTo("child_of", text(a.op, "id"))
	for _, edge := range children {
		reads.Record(edge.FromID)
	}
	return children
}
