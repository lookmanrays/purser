package work

import (
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/projection"
)

var unimplemented = func() { panic("unimplemented: P1-04c") }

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

// Register installs the work operators on g and the work and WorkSpecSet reducers on reg.
func Register(_ *gate.Gate, _ *projection.Registry) error { unimplemented(); return nil }
