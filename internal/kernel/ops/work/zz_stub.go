package work

import (
	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/projection"
)

var unimplementedP105b = func() { panic("unimplemented: P1-05b") }

// OpAssignmentDispatch is the assignment dispatch operator name.
const OpAssignmentDispatch = "assignment.dispatch"

// Settle appends the reopening and support events required by a tentative batch.
func Settle(_ *projection.Registry, _ gate.Tentative, _ []codec.EventSpec) ([]codec.EventSpec, error) {
	unimplementedP105b()
	return nil, nil
}
