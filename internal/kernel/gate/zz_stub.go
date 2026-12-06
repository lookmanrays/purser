package gate

import "github.com/lookmanrays/purser/internal/kernel/projection"

var unimplemented = func() { panic("unimplemented: P1-08g") }

// Hold asks the gate to hold a sole-op proposal for the principal, as it
// holds commitment.request_acceptance (reference Admission.hold). P1-08g.
type Hold struct {
	ExpiresAt string
	Reads     []string
}

// Approver is implemented by an operator whose held op takes effect when the
// principal approves it (reference Admission.resolve, grant.request). P1-08g.
type Approver interface {
	Approve(t Tentative, request map[string]any) (Outcome, error)
}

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
