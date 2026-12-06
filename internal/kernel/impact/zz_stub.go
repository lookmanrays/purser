package impact

import "github.com/lookmanrays/purser/internal/kernel/projection"

var unimplemented = func() { panic("unimplemented: P1-06") }

// Graph indexes the depends_on edges of one projection. Every method is pure.
type Graph struct{}

// Decision summarizes an effective decision supporting a work item.
type Decision struct {
	ID       string
	Revision int64 // effective_revision
	Choice   string
	Support  []string
}

// Transition is the data of a WorkSupportUpdated event.
type Transition struct {
	ID         string
	Commitment string
	State      string
	Generation int64
	Supports   map[string]string
	Causes     []string // sorted
}

// Issue describes an invalidated support or unmet dependency for a work item.
type Issue struct {
	Code string   // invalidated_support or unmet_dependency, in that order
	Refs []string // sorted
}

// New constructs a Graph over one immutable projection.
func New(_ projection.Projection) *Graph { unimplemented(); return nil }

// Incoming returns the sorted direct depends_on dependents of id.
func (*Graph) Incoming(_ string) []string { unimplemented(); return nil }

// Outgoing returns the sorted direct depends_on supports of id.
func (*Graph) Outgoing(_ string) []string { unimplemented(); return nil }

// Affected returns sorted reverse-reachable IDs from start, excluding start.
func (*Graph) Affected(_ string) []string { unimplemented(); return nil }

// Supports returns sorted transitive outgoing depends_on targets of work, continuing only through WorkItem records.
func (*Graph) Supports(_ string) []string { unimplemented(); return nil }

// Decisions returns sorted effective decisions in work's support closure.
func (*Graph) Decisions(_ string) []Decision { unimplemented(); return nil }

// WorkOutcomes returns direct WorkItem support outcomes for work; "" means no current outcome.
func (*Graph) WorkOutcomes(_ string) map[string]string { unimplemented(); return nil }

// Acquired returns the acquired work support outcomes for work.
func (*Graph) Acquired(_ string) map[string]string { unimplemented(); return nil }

// ChangedOutcomes returns the sorted direct WorkItem support IDs whose live outcome differs from acquired.
func (*Graph) ChangedOutcomes(_ string) []string { unimplemented(); return nil }

// Transition computes the next WorkSupportUpdated transition for work, or nil when nothing changes.
func (*Graph) Transition(_ string) *Transition { unimplemented(); return nil }

// Issues returns sorted support issues for work, ordered invalidated_support then unmet_dependency.
func (*Graph) Issues(_ string, _ bool) []Issue { unimplemented(); return nil }

// EdgesFor returns the depends_on edges within work's support closure, sorted by (FromID, ToID).
func (*Graph) EdgesFor(_ string) []projection.Edge { unimplemented(); return nil }
