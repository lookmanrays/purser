package effect

import (
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/view"
)

const (
	// OpEffectRequire declares a required effect slot.
	OpEffectRequire = "effect.require"
	// OpGrantRequest requests Git authority for approval.
	OpGrantRequest = "grant.request"
	// OpGrantRevoke revokes a previously issued grant.
	OpGrantRevoke = "grant.revoke"
	// OpEffectRequest binds an immutable effect intent.
	OpEffectRequest = "effect.request"
	// OpEffectAuthorize commits the dispatch cutoff.
	OpEffectAuthorize = "effect.authorize"
	// OpEffectReconcile records the independent Git observation.
	OpEffectReconcile = "effect.reconcile"
)

var unimplemented = func() { panic("unimplemented: P1-08c") }

// Register installs the effect reducers and operators.
func Register(_ *gate.Gate, _ *projection.Registry) error { unimplemented(); return nil }

// Bound reports whether the binding's actor, role and assignment fit the operation.
func Bound(_ map[string]any, _ gate.Binding) bool { unimplemented(); return false }

// ExecutorAccess reports whether the binding names the executor of the assignment in scope.
func ExecutorAccess(_ *view.View, _ gate.Binding) bool { unimplemented(); return false }
