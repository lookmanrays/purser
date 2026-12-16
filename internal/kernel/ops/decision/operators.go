package decision

import (
	"maps"
	"slices"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/impact"
	"github.com/lookmanrays/purser/internal/kernel/ops/work"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/store"
)

// Operator names registered by P1-07.
const (
	OpAssumptionCreate  = "assumption.create"
	OpDecisionRecord    = "decision.record"
	OpDecisionOpine     = "decision.opine"
	OpDependencyAdd     = "dependency.add"
	OpDependencyRemove  = "dependency.remove"
	OpAssumptionObserve = "assumption.observe"
)

const dependsOn = "depends_on"

type operation struct {
	name, event, fields, reference, eventOnly, recordKind string
}

var operations = []operation{
	{OpAssumptionCreate, "AssumptionCreated", "statement observer", "", "", "Assumption"},
	{OpDecisionRecord, "DecisionRecorded", "choice alternatives rationale support triggers supersedes", "", "", "Decision"},
	{OpDecisionOpine, "DecisionOpinionRecorded", "decision opinion", "decision", " author", "DecisionOpinion"},
	{OpDependencyAdd, "DependencyAdded", "support", "support", "", ""},
	{OpDependencyRemove, "DependencyRemoved", "support", "support", "", ""},
	{OpAssumptionObserve, "PremiseObserved", "assumption finding", "assumption", " observer artifact_sha256", "Observation"},
}

type operator struct {
	operation
	reg *projection.Registry
}

// Register installs decision operators and event reducers.
func Register(g *gate.Gate, reg *projection.Registry) error {
	for _, spec := range operations {
		if err := reg.Register(spec.event, 1, spec.reduce); err != nil {
			return err
		}
		if err := g.Register(operator{spec, reg}); err != nil {
			return err
		}
	}
	return nil
}

func (o operator) Name() string { return o.name }

func (o operation) valid(data map[string]any) bool {
	if o.reference != "" && !codec.ValidID(text(data, o.reference)) {
		return false
	}
	switch o.name {
	case OpAssumptionCreate:
		return nonblank(text(data, "statement")) && nonblank(text(data, "observer"))
	case OpDecisionRecord:
		return validDecision(data)
	case OpDecisionOpine:
		return nonblank(text(data, "opinion"))
	case OpAssumptionObserve:
		return data["finding"] == "confirms" || data["finding"] == "contradicts"
	default:
		return true
	}
}

func (o operator) bound(op map[string]any, b gate.Binding) bool {
	switch {
	case o.name == OpAssumptionObserve:
		return b.Role == "observer" && b.Premise != nil && b.Assignment != nil && *b.Assignment == op["assumption"]
	case o.name == OpDecisionOpine && b.Role == "executor":
		return b.Assignment != nil
	default:
		return (b.Role == "principal" || b.Role == "planner") && b.Assignment == nil
	}
}

func executorSupports(p projection.Projection, graph *impact.Graph, desired string, b gate.Binding) (string, []string) {
	row, _ := p.Record(*b.Assignment)
	if row.Kind != "Assignment" || b.Commitment == nil || row.Commitment != *b.Commitment ||
		row.Fields["executor"] != b.ActorID || row.Fields["state"] != "current" {
		return "", nil
	}
	key := text(row.Fields, "work")
	supports := graph.Supports(key)
	if !slices.Contains(supports, desired) {
		return "", nil
	}
	return key, supports
}

func (o operator) PriorAccess(at store.Snapshot, op map[string]any, b gate.Binding) bool {
	if !o.bound(op, b) {
		return false
	}
	if b.Role != "executor" {
		return true
	}
	key, _ := executorSupports(at.Projection, impact.New(at.Projection), text(op, "decision"), b)
	return key != ""
}

func (o operator) Apply(t gate.Tentative, op map[string]any, reads *gate.ReadSet) (gate.Outcome, error) {
	if !exact(op, "op id "+o.fields) || !o.valid(op) {
		return refused("invalid_op"), nil
	}
	if !o.bound(op, t.Binding) || o.name == OpAssumptionCreate && op["observer"] == t.Binding.ActorID {
		return refused("forbidden"), nil
	}

	graph := impact.New(t.Projection)
	if code := o.read(t, graph, op, reads); code != "" {
		return refused(code), nil
	}
	data := maps.Clone(op)
	delete(data, "op")
	data["commitment"] = t.Commitment
	if code := o.check(t.Projection, graph, data, t.Binding.ActorID); code != "" {
		return refused(code), nil
	}
	switch o.name {
	case OpDecisionRecord:
		for _, field := range []string{"support", "triggers"} {
			data[field] = sortedText(slices.Clone(data[field].([]any)))
		}
	case OpDecisionOpine:
		data["author"] = t.Binding.ActorID
	case OpAssumptionObserve:
		if t.Artifacts == nil {
			return gate.Outcome{}, &codec.Error{Code: "unavailable", Detail: "no artifact store"}
		}
		data["observer"] = t.Binding.ActorID
		digest, err := t.Artifacts.Put(t.Binding.Premise.Artifact)
		if err != nil {
			return gate.Outcome{}, err
		}
		data["artifact_sha256"] = digest
	}
	events, err := work.Settle(o.reg, t, []codec.EventSpec{{Type: o.event, EventVersion: 1, Data: data}})
	return gate.Outcome{Events: events}, err
}

func refused(code string) gate.Outcome { return gate.Outcome{Rejection: &gate.Rejection{Code: code}} }
