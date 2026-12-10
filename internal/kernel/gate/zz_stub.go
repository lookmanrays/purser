package gate

import "github.com/lookmanrays/purser/internal/kernel/codec"

var unimplemented = func() { panic("unimplemented: P1-07") }

// Premise is the evidence an observer measured for an assumption.
type Premise struct {
	Artifact []byte
}

// Collection records a read of a collection.
func (*ReadSet) Collection(_ string, _ func(codec.Event) bool) {
	unimplemented()
}
