package effect

import (
	"strings"

	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/projection"
)

// Names of the effect and grant operators.
const (
	OpEffectRequire   = "effect.require"
	OpGrantRequest    = "grant.request"
	OpGrantRevoke     = "grant.revoke"
	OpEffectRequest   = "effect.request"
	OpEffectAuthorize = "effect.authorize"
	OpEffectReconcile = "effect.reconcile"
)

// Register installs the effect reducers and operators.
func Register(g *gate.Gate, reg *projection.Registry) error {
	if err := RegisterEvents(reg); err != nil {
		return err
	}
	for _, spec := range []struct{ name, fields string }{
		{OpEffectRequire, "work slot repository repository_instance resource paths"},
		{OpGrantRequest, "work slot repository resource paths assignment generation grantee expires_at"},
		{OpGrantRevoke, ""},
		{OpEffectRequest, "intent"},
		{OpEffectAuthorize, "effect"},
		{OpEffectReconcile, "effect attempt"},
	} {
		op := operator{spec.name, strings.Fields("op id " + spec.fields), reg}
		var impl gate.Operator = op
		if spec.name == OpGrantRequest {
			impl = grantRequester{op}
		}
		if err := g.Register(impl); err != nil {
			return err
		}
	}
	return nil
}
