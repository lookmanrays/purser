package work

import (
	"slices"
	"strings"
	"unicode"

	"github.com/lookmanrays/purser/internal/kernel/artifacts"
	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/store"
)

// Operator names registered by P1-04c.
const (
	OpWorkCreate        = "work.create"
	OpWorkCoverage      = "work.coverage"
	OpWorkAssign        = "work.assign"
	OpResultSubmit      = "result.submit"
	OpObligationSet     = "obligation.set"
	OpRunOpen           = "run.open"
	OpObservationRecord = "observation.record"
	OpEvidenceRecord    = "evidence.record"
	OpObligationWaive   = "obligation.waive"
	OpWorkSpec          = "work.spec" // v2
)

var _ gate.ArtifactStore = (*artifacts.Store)(nil)
var _ gate.PriorAccess = operator{}

type operator struct{ name, event, fields, roles string }

// OpAssignmentDispatch names the receipt-only local assignment cutoff.
const OpAssignmentDispatch = "assignment.dispatch"

var operators = []workOperator{
	operator{OpWorkCreate, "WorkCreated", "parent title", "principal planner executor"},
	operator{OpWorkCoverage, "CoverageSet", "kind k", "principal planner"},
	operator{OpWorkAssign, "WorkAssigned", "work executor", "principal planner"},
	operator{OpAssignmentDispatch, "", "", "executor"},
	operator{OpResultSubmit, "ResultSubmitted", "assignment candidate", "executor"},
	operator{OpObligationSet, "ObligationSet", "work version title observer verifier definition_sha256 environment_sha256", "principal verifier"},
	operator{OpRunOpen, "RunOpened", "obligation result", "principal planner"},
	operator{OpObservationRecord, "ObservationRecorded", "run", "observer"},
	operator{OpEvidenceRecord, "EvidenceRecorded", "run observation verdict", "verifier"},
	operator{OpObligationWaive, "ObligationWaived", "obligation version result reason", "principal"},
	operator{OpWorkSpec, "WorkSpecSet", "spec", "principal planner"},
	closureOperator{operator{OpWorkClose, "WorkClosed", "", "closure"}},
	closureOperator{operator{OpWorkAccept, "WorkClosed", "outcome", "principal"}},
}

// Register installs the work operators and their event reducers.
func Register(g *gate.Gate, reg *projection.Registry) error {
	if err := RegisterEvents(reg); err != nil {
		return err
	}
	if err := reg.Register("WorkSpecSet", 1, reduceWorkEvent("WorkSpecSet", []string{"id", "spec"})); err != nil {
		return err
	}
	for _, op := range operators {
		if err := g.Register(settlingOperator{workOperator: op, reg: reg}); err != nil {
			return err
		}
	}
	return nil
}

func (o operator) Name() string { return o.name }

func (o operator) valid(op map[string]any) bool {
	keys := strings.Fields("op id " + o.fields)
	if !exactFields(op, keys...) || op["op"] != o.name {
		return false
	}
	for _, key := range keys {
		value := op[key]
		switch {
		case key == "kind" || key == "k":
			// The coverage pair is checked together below.
		case key == "id" || linkKinds[key] != "":
			if !codec.ValidID(text(op, key)) {
				return false
			}
		case key == "title" || key == "reason" || key == "executor" || key == "observer" || key == "verifier":
			if strings.TrimFunc(text(op, key), pythonWhitespace) == "" {
				return false
			}
		default:
			if !validEventField(key, value) {
				return false
			}
		}
	}
	return o.name != OpWorkCoverage || validWorkCoverage(map[string]any{"kind": op["kind"], "k": op["k"]})
}

func pythonWhitespace(r rune) bool {
	return unicode.IsSpace(r) || r >= '\x1c' && r <= '\x1f'
}

func (o operator) bound(op map[string]any, b gate.Binding) bool {
	if !slices.Contains(strings.Fields(o.roles), b.Role) {
		return false
	}
	if b.Role == "principal" || b.Role == "planner" || b.Role == "closure" {
		return b.Assignment == nil
	}
	if b.Assignment == nil {
		return false
	}
	switch o.name {
	case OpWorkCreate:
		return true
	case OpObligationSet:
		return *b.Assignment == op["id"] && b.ActorID == op["verifier"] && b.Criterion != nil
	case OpAssignmentDispatch:
		return *b.Assignment == op["id"]
	case OpResultSubmit:
		return *b.Assignment == op["assignment"]
	default:
		return *b.Assignment == op["run"]
	}
}

func (o operator) PriorAccess(at store.Snapshot, op map[string]any, b gate.Binding) bool {
	if !o.bound(op, b) {
		return false
	}
	if o.name != OpWorkCreate || b.Role != "executor" {
		return true
	}
	a, _ := at.Projection.Record(*b.Assignment)
	return currentExecutor(a, b.ActorID) && a.Fields["work"] == op["parent"]
}

func currentExecutor(assignment projection.Record, actor string) bool {
	return assignment.Kind == "Assignment" && assignment.Fields["state"] == "current" &&
		assignment.Fields["executor"] == actor
}

func text(fields map[string]any, key string) string {
	value, _ := fields[key].(string)
	return value
}

func number(fields map[string]any, key string) int64 {
	value, _ := fields[key].(int64)
	return value
}
