package work

import (
	"github.com/lookmanrays/purser/internal/kernel/artifacts"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/impact"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/view"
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
func (a *workAdmission) authorize(name string, refs []string) string {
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
			parentID := text(a.op, "parent")
			parent := a.get(parentID, "WorkItem")
			if assignment.Fields["work"] != parentID || parent["state"] == "closed" ||
				len(a.supportGraph().Issues(parentID, false)) != 0 {
				return "forbidden"
			}
		}
	}
	return ""
}

// recordReads declares every dependency before Apply checks lifecycle state.
func (a *workAdmission) recordReads(name string, refs []string, reads *gate.ReadSet) []projection.Edge {
	reads.Record(a.Commitment)
	if a.Binding.Assignment != nil {
		refs = append(refs, *a.Binding.Assignment)
	}
	if name == OpWorkCreate && a.Binding.Role == "executor" {
		// The executor's parent supports also contribute their one-hop links.
		refs = append(refs, a.supportGraph().Supports(text(a.op, "parent"))...)
	}
	for _, id := range refs {
		reads.Record(id)
		if name != OpObservationRecord && name != OpEvidenceRecord && name != OpWorkSpec {
			row, _ := a.Projection.Record(id)
			for _, field := range []string{"work", "assignment", "result"} {
				if linked := text(row.Fields, field); linked != "" {
					reads.Record(linked)
					refs = append(refs, linked)
				}
			}
		}
	}
	a.recordSupportReads(name, refs, reads)
	if name != OpWorkCoverage {
		return nil
	}
	children := a.Projection.EdgesTo("child_of", text(a.op, "id"))
	for _, edge := range children {
		reads.Record(edge.FromID)
	}
	return children
}

func (a *workAdmission) recordSupportReads(name string, refs []string, reads *gate.ReadSet) {
	switch name {
	case OpAssignmentDispatch:
		current := view.New(a.Projection)
		a.graph = current.Graph()
		for _, id := range refs {
			for _, read := range current.Reads(id) {
				reads.Record(read)
			}
		}
	case OpWorkAssign, OpResultSubmit, OpRunOpen, OpObligationWaive:
		graph := a.supportGraph()
		for _, id := range refs {
			if row, _ := a.Projection.Record(id); row.Kind == "WorkItem" {
				for _, support := range graph.Supports(id) {
					reads.Record(support)
				}
			}
		}
	}
}

func (a *workAdmission) supportGraph() *impact.Graph {
	if a.graph == nil {
		a.graph = impact.New(a.Projection)
	}
	return a.graph
}

func (a *workAdmission) checkSupport(id string, reassign bool) *gate.Rejection {
	issues := a.supportGraph().Issues(id, reassign)
	if len(issues) == 0 {
		return nil
	}
	reasons := make([]view.Reason, len(issues))
	for i, issue := range issues {
		reasons[i] = view.Reason(issue)
	}
	return workRejection("invalidated_support", id, reasons)
}
