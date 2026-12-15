package gate

import "github.com/lookmanrays/purser/internal/kernel/codec"

var unimplementedDecisionGate = func() { panic("unimplemented: P1-07a") }

// Premise is the evidence an observer measured for an assumption.
type Premise struct {
	Artifact []byte
}

// Collection records a set read whose predicate matches a membership change.
func (*ReadSet) Collection(_ string, _ func(e codec.Event) bool) {
	unimplementedDecisionGate()
}
