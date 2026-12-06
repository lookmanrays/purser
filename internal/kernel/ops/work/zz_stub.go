package work

import "github.com/lookmanrays/purser/internal/kernel/projection"

var unimplemented = func() { panic("unimplemented: P1-04b") }

// RegisterEvents installs the work event reducers on reg.
func RegisterEvents(_ *projection.Registry) error { unimplemented(); return nil }
