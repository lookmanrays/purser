package effect

import (
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/projection"
)

const (
	// Capability is the Git effect capability.
	Capability = "git.commit"
	// Broker is the trusted Git broker actor.
	Broker = "broker:git"
	// Observer is the trusted Git observer actor.
	Observer = "observer:git"
)

var unimplemented = func() { panic("unimplemented: P1-08a") }

// RegisterEvents registers the six effect event reducers.
func RegisterEvents(_ *projection.Registry) error {
	unimplemented()
	return nil
}

// IntentDigest hashes the canonical intent in the effect domain.
func IntentDigest(_ map[string]any) (string, error) {
	unimplemented()
	return "", nil
}

// ReceiptRef derives the protected receipt ref from the intent digest.
func ReceiptRef(_ string) string {
	unimplemented()
	return ""
}

// ValidIntent reports whether the value is a valid Git effect intent.
func ValidIntent(_ any) bool {
	unimplemented()
	return false
}

// Observes reports whether the trusted Git report supports the stated disposition of the attempt.
func Observes(_ gate.GitObservation, _ map[string]any, _ string) bool {
	unimplemented()
	return false
}
