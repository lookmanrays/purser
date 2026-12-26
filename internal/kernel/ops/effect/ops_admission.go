package effect

import (
	"maps"
	"reflect"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/ops/work"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/store"
	"github.com/lookmanrays/purser/internal/kernel/view"
)

type operator struct {
	name   string
	fields []string
	reg    *projection.Registry
}

func (o operator) Name() string { return o.name }

// Bound reports whether the trusted actor, role and assignment fit the op.
func Bound(op map[string]any, b gate.Binding) bool {
	unassigned := b.Assignment == nil
	switch op["op"] {
	case OpEffectAuthorize:
		return b.Role == "broker" && b.ActorID == Broker && !unassigned && *b.Assignment == op["effect"]
	case OpEffectReconcile:
		return b.Role == "observer" && b.ActorID == Observer && !unassigned && *b.Assignment == op["attempt"]
	case OpEffectRequest:
		intent, _ := op["intent"].(map[string]any)
		return b.Role == "executor" && !unassigned && *b.Assignment == intent["assignment"]
	case OpGrantRequest:
		if b.Role == "executor" {
			return !unassigned && *b.Assignment == op["assignment"] && b.ActorID == op["grantee"]
		}
		fallthrough
	case OpEffectRequire:
		return unassigned && (b.Role == "principal" || b.Role == "planner")
	case OpGrantRevoke:
		return unassigned && b.Role == "principal"
	default:
		return false
	}
}

// ExecutorAccess reports whether the snapshot records the binding's actor as
// the executor of the binding's assignment in its commitment.
func ExecutorAccess(v *view.View, b gate.Binding) bool {
	return b.Assignment != nil && b.Commitment != nil && v.AssignmentHeldBy(*b.Assignment, *b.Commitment, b.ActorID)
}

func (o operator) PriorAccess(at store.Snapshot, op map[string]any, b gate.Binding) bool {
	return Bound(op, b) && (b.Role != "executor" || ExecutorAccess(view.New(at.Projection), b))
}

func (o operator) validate(op map[string]any, principal string) ([]string, bool) {
	if len(op) != len(o.fields) {
		return nil, false
	}
	var refs []string
	for _, key := range o.fields {
		value, ok := op[key]
		if !ok {
			return nil, false
		}
		switch key {
		case "id", "work", "assignment", "effect", "attempt", "slot", "repository":
			id, _ := value.(string)
			if !codec.ValidID(id) {
				return nil, false
			}
			if key != "slot" && key != "repository" {
				refs = append(refs, id)
			}
		case "paths":
			paths, ok := stringList(value)
			if !ok || len(paths) == 0 || !gate.ValidGitPaths(paths) {
				return nil, false
			}
		case "resource":
			if !gate.ValidBranch(text(op, key)) {
				return nil, false
			}
		case "repository_instance":
			if !hash.MatchString(text(op, key)) {
				return nil, false
			}
		case "expires_at":
			if _, err := codec.ParseTime(text(op, key)); err != nil {
				return nil, false
			}
		case "generation":
			if !positiveInteger(value) {
				return nil, false
			}
		case "grantee":
			if !nonblank(value) || value == Broker || value == Observer || value == principal {
				return nil, false
			}
		case "intent":
			if !ValidIntent(value) || object(op, key)["effect"] != op["id"] {
				return nil, false
			}
			intent := object(op, key)
			for _, field := range []string{"commitment", "work", "assignment", "grant"} {
				refs = append(refs, text(intent, field))
			}
		}
	}
	return refs, o.name != OpGrantRequest || op["id"] != op["assignment"]
}

type admission struct {
	gate.Tentative
	view *view.View
}

func (o operator) Apply(t gate.Tentative, op map[string]any, reads *gate.ReadSet) (gate.Outcome, error) {
	if (o.name == OpGrantRequest || o.name == OpEffectAuthorize) && t.OpCount != 1 {
		return refused("invalid_op")
	}
	refs, valid := o.validate(op, t.Binding.PrincipalID)
	if !valid {
		return refused("invalid_op")
	}
	if !Bound(op, t.Binding) ||
		o.name == OpEffectAuthorize && t.Binding.GitPreparation == nil ||
		o.name == OpEffectReconcile && t.Binding.GitObservation == nil {
		return refused("forbidden")
	}
	for _, id := range refs {
		if row, found := t.Projection.Record(id); found && row.Commitment != t.Commitment {
			return refused("not_found")
		}
	}

	a := admission{t, view.New(t.Projection)}
	if t.Binding.Role == "executor" && !ExecutorAccess(a.view, t.Binding) {
		return refused("forbidden")
	}
	id := text(op, "id")
	prior, exists := t.Projection.Record(id)
	logicalRetry := o.name == OpEffectRequest && t.OpCount == 1 && prior.Kind == "Effect" &&
		reflect.DeepEqual(prior.Fields["intent"], op["intent"])
	keys := append(refs, t.Commitment)
	if !logicalRetry {
		for _, id := range keys {
			reads.Record(id)
		}
		a.readIntent(o.name, op, reads)
	}
	if code := a.commitmentStatus(); code != "" {
		return refused(code)
	}

	var out gate.Outcome
	var err error
	switch o.name {
	case OpEffectRequire, OpGrantRequest, OpEffectAuthorize, OpEffectReconcile:
		if exists {
			return refused("id_exists")
		}
	}
	switch o.name {
	case OpEffectRequire:
		target := a.get(text(op, "work"), "WorkItem")
		if target == nil {
			return refused("not_found")
		}
		if slotOf(target, text(op, "slot")) != nil {
			return refused("slot_occupied")
		}
		out = emitted("EffectRequired", a.eventData(op), nil)
	case OpGrantRequest:
		if code := a.checkGrant(op); code != "" {
			return refused(code)
		}
		return gate.Outcome{Hold: &gate.Hold{ExpiresAt: text(op, "expires_at"), Reads: keys}}, nil
	case OpGrantRevoke:
		return a.revoke(id, op)
	case OpEffectRequest:
		out, err = a.bindIntent(id, object(op, "intent"), prior)
	case OpEffectAuthorize:
		return a.authorize(id, op)
	case OpEffectReconcile:
		out, err = a.reconcile(op)
	}
	if err != nil || out.Rejection != nil {
		return out, err
	}
	out.Events, err = work.Settle(o.reg, t, out.Events)
	return out, err
}

func (a admission) commitmentStatus() string {
	commitment := a.get(a.Commitment, "Commitment")
	switch {
	case commitment == nil:
		return "not_found"
	case commitment["state"] != "active" && commitment["state"] != "satisfied":
		return "invalid_transition"
	default:
		return ""
	}
}

func (a admission) get(id, kind string) map[string]any {
	row, _ := a.Projection.Record(id)
	if row.Kind == kind && row.Commitment == a.Commitment {
		return row.Fields
	}
	return nil
}

func (a admission) eventData(op map[string]any) map[string]any {
	data := maps.Clone(op)
	delete(data, "op")
	data["commitment"] = a.Commitment
	return data
}

func emitted(kind string, data, details map[string]any) gate.Outcome {
	return gate.Outcome{
		Events:  []codec.EventSpec{{Type: kind, EventVersion: 1, Data: data}},
		Details: details,
	}
}

func refused(code string) (gate.Outcome, error) {
	return gate.Outcome{Rejection: &gate.Rejection{Code: code}}, nil
}

func slotOf(work map[string]any, slot string) map[string]any {
	return object(object(work, "effect_slots"), slot)
}

func text(data map[string]any, key string) string {
	s, _ := data[key].(string)
	return s
}

func object(data map[string]any, key string) map[string]any {
	value, _ := data[key].(map[string]any)
	return value
}
