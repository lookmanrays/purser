package view

import (
	"cmp"
	"reflect"
	"slices"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/projection"
)

// Unresolved reports whether an attempt is dispatching or pending.
func Unresolved(state string) bool {
	return state == "dispatching" || state == "pending"
}

// GrantState returns revoked, expired or active at the given instant.
func GrantState(grant map[string]any, at time.Time) string {
	switch {
	case grant["state"] == "revoked":
		return "revoked"
	case codec.FormatTime(at) >= text(grant, "expires_at"):
		return "expired"
	default:
		return "active"
	}
}

// LiveAuthority checks whether the effect intent still has authority.
func (v *View) LiveAuthority(intent map[string]any, repositoryInstance string, changedPaths []string, at time.Time) string {
	workID := text(intent, "work")
	commitment := text(intent, "commitment")
	assignmentID := text(intent, "assignment")
	work := v.fields(workID)
	slot := effectSlot(work, text(intent, "slot"))
	grantRow := v.records[text(intent, "grant")]
	assignment := v.records[assignmentID]
	if len(slot) == 0 || grantRow.Kind != "AuthorityGrant" || assignment.Kind != "Assignment" {
		return "scope_mismatch"
	}

	grant := grantRow.Fields
	for _, key := range []string{"work", "slot", "assignment", "repository", "resource", "capability"} {
		value := text(intent, key)
		if value == "" || grant[key] != value {
			return "scope_mismatch"
		}
	}
	generation := intent["generation"]
	executor := text(assignment.Fields, "executor")
	if generation == nil || !reflect.DeepEqual(grant["generation"], generation) ||
		commitment == "" || grantRow.Commitment != commitment || executor == "" || grant["grantee"] != executor ||
		repositoryInstance == "" || slot["repository_instance"] != repositoryInstance || !allowsPaths(grant["paths"], changedPaths) {
		return "scope_mismatch"
	}

	if v.fields(commitment)["state"] != "active" || assignment.Fields["state"] != "current" ||
		work["assignment"] != assignmentID || !reflect.DeepEqual(work["generation"], generation) ||
		intent["target"] == nil || !reflect.DeepEqual(work["candidate"], intent["target"]) {
		return "inactive_assignment"
	}
	if len(v.graph.Issues(workID, false)) != 0 {
		return "invalidated_support"
	}
	if state := GrantState(grant, at); state != "active" {
		return "grant_" + state
	}
	return ""
}

// RefAttempts lists same-ref attempt history across commitments in record-ID order.
func (v *View) RefAttempts(effect map[string]any) []projection.Record {
	intent, _ := effect["intent"].(map[string]any)
	resource := text(intent, "resource")
	repository := text(intent, "repository")
	instance := text(effect, "repository_instance")
	attempts := []projection.Record{}
	if resource == "" {
		return attempts
	}
	for _, row := range v.records {
		if row.Kind == "EffectAttempt" && row.Fields["resource"] == resource &&
			((instance != "" && row.Fields["repository_instance"] == instance) ||
				(repository != "" && row.Fields["repository"] == repository)) {
			attempts = append(attempts, row)
		}
	}
	slices.SortFunc(attempts, func(a, b projection.Record) int { return cmp.Compare(a.ID, b.ID) })
	return attempts
}

// Dispatchable returns the refusal code or an empty string for an eligible effect.
func (v *View) Dispatchable(effect map[string]any, at time.Time) string {
	if effect["state"] != "ready" && effect["state"] != "confirmed_absent" {
		return "effect_unavailable"
	}
	intent, _ := effect["intent"].(map[string]any)
	slot := effectSlot(v.fields(text(intent, "work")), text(intent, "slot"))
	if id := text(intent, "effect"); id == "" || slot["effect"] != id {
		return "effect_unavailable"
	}

	paths, ok := stringList(effect["changed_paths"])
	if !ok {
		return "scope_mismatch"
	}
	if code := v.LiveAuthority(intent, text(effect, "repository_instance"), paths, at); code != "" {
		return code
	}
	for _, attempt := range v.RefAttempts(effect) {
		if Unresolved(text(attempt.Fields, "state")) {
			return "ref_unresolved"
		}
	}
	return ""
}

func effectSlot(work map[string]any, id string) map[string]any {
	slots, _ := work["effect_slots"].(map[string]any)
	slot, _ := slots[id].(map[string]any)
	return slot
}

func allowsPaths(ceiling any, measured []string) bool {
	allowed, ok := stringList(ceiling)
	if !ok {
		return false
	}
	paths := make(map[string]struct{}, len(allowed))
	for _, path := range allowed {
		paths[path] = struct{}{}
	}
	for _, path := range measured {
		if _, ok := paths[path]; !ok {
			return false
		}
	}
	return true
}

func stringList(value any) ([]string, bool) {
	switch list := value.(type) {
	case []string:
		return slices.Clone(list), true
	case []any:
		paths := make([]string, len(list))
		for i, value := range list {
			path, ok := value.(string)
			if !ok {
				return nil, false
			}
			paths[i] = path
		}
		return paths, true
	default:
		return nil, false
	}
}
