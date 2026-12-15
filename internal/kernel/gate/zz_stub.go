package gate

import "github.com/lookmanrays/purser/internal/kernel/codec"

var unimplementedDecisionGate = func() { panic("unimplemented: P1-07a") }

// Premise is the evidence an observer measured for an assumption.
type Premise struct {
	Artifact []byte
}

// CollectionFamily identifies a shared mapping from committed events to collection keys.
type CollectionFamily struct{}

// NewCollectionFamily constructs a family to share across its declarations.
func NewCollectionFamily(_ func(e codec.Event) []string) *CollectionFamily {
	unimplementedDecisionGate()
	return nil
}

// Collection declares full keys in a collection family.
func (*ReadSet) Collection(_ *CollectionFamily, _ ...string) {
	unimplementedDecisionGate()
}
