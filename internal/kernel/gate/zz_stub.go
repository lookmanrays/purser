package gate

import "github.com/lookmanrays/purser/internal/kernel/projection"

var unimplemented = func() { panic("unimplemented: P1-08g") }

// Redelivery reads the receipt an exact retry would get, without appending
// (reference gate.redelivery). P1-08g.
func (*Gate) Redelivery(_ Binding, _ []byte) (projection.Receipt, bool, error) {
	unimplemented()
	return projection.Receipt{}, false, nil
}

// AuthorizeAttempt admits a sole effect.authorize proposal; release is true only
// for the call that committed it (reference gate.authorize_attempt). P1-08g.
func (*Gate) AuthorizeAttempt(_ Binding, _ []byte) (projection.Receipt, bool, error) {
	unimplemented()
	return projection.Receipt{}, false, nil
}
