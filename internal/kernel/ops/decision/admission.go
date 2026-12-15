package decision

import (
	"slices"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/impact"
	"github.com/lookmanrays/purser/internal/kernel/projection"
)

func (o operator) read(t gate.Tentative, graph *impact.Graph, op map[string]any, reads *gate.ReadSet) string {
	refs := []string{text(op, "id")}
	if o.reference != "" {
		refs = append(refs, text(op, o.reference))
	}
	previous := text(op, "supersedes")
	if o.name == OpDecisionRecord {
		for _, id := range op["support"].([]any) {
			refs = append(refs, id.(string))
		}
		if previous != "" {
			refs = append(refs, previous)
		}
	}
	for _, id := range refs {
		if row, ok := t.Projection.Record(id); ok && row.Commitment != t.Commitment {
			return "not_found"
		}
	}
	if t.Binding.Role == "executor" {
		key, supports := executorSupports(t.Projection, graph, text(op, "decision"), t.Binding)
		if key == "" {
			return "forbidden"
		}
		refs = append(refs, key, *t.Binding.Assignment)
		refs = append(refs, supports...)
	}
	if previous != "" {
		refs = append(refs, graph.Incoming(previous)...)
		reads.Collection(incomingDependencies, incomingKey(previous))
	}
	if o.name == OpAssumptionObserve {
		premise := text(op, "assumption")
		reads.Collection(incomingDependencies, incomingKey(premise))
		for _, id := range graph.Affected(premise) {
			if assignment := assignmentOf(t.Projection, id); assignment != "" {
				refs = append(refs, assignment)
			}
			reads.Collection(incomingDependencies, incomingKey(id))
		}
		if t.Base != nil {
			for _, id := range impact.New(*t.Base).Affected(premise) {
				reads.Collection(incomingDependencies, incomingKey(id))
			}
		}
	}
	for _, id := range append(refs, t.Commitment) {
		reads.Record(id)
	}
	return ""
}

var incomingDependencies = gate.NewCollectionFamily(func(event codec.Event) []string {
	data := event.Data
	switch event.Type {
	case "DependencyAdded", "DependencyRemoved":
		return []string{incomingKey(text(data, "support"))}
	case "DecisionRecorded":
		keys := []string{incomingKey(text(data, "id"))}
		support, _ := data["support"].([]any)
		for _, id := range support {
			if key, ok := id.(string); ok {
				keys = append(keys, incomingKey(key))
			}
		}
		if previous := text(data, "supersedes"); previous != "" {
			keys = append(keys, incomingKey(previous))
		}
		return keys
	default:
		return nil
	}
})

func incomingKey(id string) string { return dependsOn + ":incoming:" + id }

func assignmentOf(p projection.Projection, id string) string {
	return text(record(p, id).Fields, "assignment")
}

func scoped(p projection.Projection, scope, id string, kinds ...string) projection.Record {
	row := record(p, id)
	if row.Commitment == scope && slices.Contains(kinds, row.Kind) {
		return row
	}
	return projection.Record{}
}

func (o operation) check(p projection.Projection, graph *impact.Graph, data map[string]any, actor string) string {
	id, scope := text(data, "id"), text(data, "commitment")
	if _, exists := p.Record(id); exists && o.reference != "support" {
		return "id_exists"
	}
	switch o.name {
	case OpDecisionRecord:
		for _, item := range data["support"].([]any) {
			row := scoped(p, scope, item.(string), "Assumption")
			switch {
			case row.ID == "":
				return "not_found"
			case row.Fields["state"] != "held":
				return "invalidated_support"
			case actor != "" && row.Fields["observer"] == actor:
				return "forbidden"
			}
		}
		if previous := text(data, "supersedes"); previous != "" {
			row := scoped(p, scope, previous, "Decision")
			if row.ID == "" {
				return "not_found"
			}
			if row.Fields["state"] != "reconsidering" {
				return "invalid_transition"
			}
		}
	case OpDecisionOpine:
		if scoped(p, scope, text(data, "decision"), "Decision").ID == "" {
			return "not_found"
		}
	case OpAssumptionObserve:
		premise := text(data, "assumption")
		row := scoped(p, scope, premise, "Assumption")
		if row.ID == "" {
			return "not_found"
		}
		if actor != "" {
			if row.Fields["observer"] != actor {
				return "forbidden"
			}
			for _, id := range graph.Affected(premise) {
				if record(p, assignmentOf(p, id)).Fields["executor"] == actor {
					return "forbidden"
				}
			}
		}
	case OpDependencyAdd, OpDependencyRemove:
		support := text(data, "support")
		target := scoped(p, scope, support, "WorkItem", "Decision", "Assumption")
		if scoped(p, scope, id, "WorkItem").ID == "" || target.ID == "" {
			return "not_found"
		}
		exists := slices.Contains(graph.Outgoing(id), support)
		if o.name == OpDependencyRemove && !exists {
			return "not_found"
		}
		if o.name == OpDependencyAdd && (exists || target.Fields["state"] == "superseded") {
			return "invalid_transition"
		}
	}
	return ""
}
