package decision

import (
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/projection"
)

var unimplemented = func() { panic("unimplemented: P1-07") }

const (
	// OpAssumptionCreate declares a held premise.
	OpAssumptionCreate = "assumption.create"
	// OpDecisionRecord records or replaces a decision.
	OpDecisionRecord = "decision.record"
	// OpDecisionOpine records an opinion about a decision.
	OpDecisionOpine = "decision.opine"
	// OpDependencyAdd adds a work dependency.
	OpDependencyAdd = "dependency.add"
	// OpDependencyRemove removes a work dependency.
	OpDependencyRemove = "dependency.remove"
	// OpAssumptionObserve records an independent observation of a premise.
	OpAssumptionObserve = "assumption.observe"
)

// Register installs decision operators and event reducers.
func Register(_ *gate.Gate, _ *projection.Registry) error {
	unimplemented()
	return nil
}
