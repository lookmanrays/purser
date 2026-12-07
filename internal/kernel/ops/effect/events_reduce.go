package effect

import (
	"fmt"
	"maps"
	"slices"
)

func (e *effectEdit) require() error {
	work, slot := e.attrs["work"].(string), e.attrs["slot"].(string)
	slots, ok := e.workSlots(work)
	if _, exists := slots[slot]; !ok || exists {
		return e.invalid("invalid work or occupied slot")
	}
	if err := e.put(e.id, "Effect", map[string]any{"work": work, "slot": slot, "state": "required"}, true); err != nil {
		return err
	}
	policy := pick(e.attrs, "repository", "repository_instance", "resource", "paths")
	policy["effect"] = e.id
	return e.setSlot(work, slot, slots, policy)
}

func (e *effectEdit) issue() error {
	data := e.attrs
	slots, ok := e.workSlots(data["work"].(string))
	slot, _ := slots[data["slot"].(string)].(map[string]any)
	instance, valid := slot["repository_instance"].(string)
	if !ok || !valid || slot["repository"] != data["repository"] || slot["resource"] != data["resource"] ||
		!pathsSubset(data["paths"], slot["paths"]) || data["principal"] != e.principal ||
		!nonblank(data["grantee"]) || !positiveInteger(data["generation"]) {
		return e.invalid("grant fields or scope do not match the slot")
	}
	data["state"], data["capability"], data["repository_instance"] = "active", Capability, instance
	return e.put(e.id, "AuthorityGrant", data, true)
}

func (e *effectEdit) revoke() error {
	grant, found := e.get(e.id, "AuthorityGrant")
	inFlight, ok := e.attrs["in_flight"].([]any)
	if !found || grant["state"] != "active" || e.attrs["principal"] != e.principal || !ok {
		return e.invalid("invalid grant revocation")
	}
	// Projection records are sorted by ID. The reference scans all attempts of the grant.
	expected := make([]any, 0)
	for _, row := range e.Records {
		if row.Kind == "EffectAttempt" && row.Fields["grant"] == e.id && unresolved(row.Fields["state"]) {
			expected = append(expected, row.ID)
		}
	}
	if !slices.EqualFunc(inFlight, expected, func(got, want any) bool {
		return got == want.(string)
	}) {
		return e.invalid("in_flight does not match unresolved attempts")
	}
	return e.put(e.id, "AuthorityGrant", map[string]any{
		"state": "revoked", "in_flight_at_revocation": expected,
	}, false)
}

func (e *effectEdit) bind() error {
	data := e.attrs
	intent, _ := data["intent"].(map[string]any)
	if !ValidIntent(intent) || intent["effect"] != e.id || intent["commitment"] != e.scope {
		return e.invalid("invalid or mismatched intent")
	}
	work, slot := intent["work"].(string), intent["slot"].(string)
	slots, found := e.workSlots(work)
	policy, _ := slots[slot].(map[string]any)
	grant, grantFound := e.get(intent["grant"].(string), "AuthorityGrant")
	if !found || !grantFound || policy["repository_instance"] != data["repository_instance"] ||
		policy["repository"] != intent["repository"] || policy["resource"] != intent["resource"] ||
		!pathsSubset(data["changed_paths"], grant["paths"]) {
		return e.invalid("intent does not match slot or grant")
	}
	former, _ := policy["effect"].(string)
	old, found := e.get(former, "Effect")
	state := old["state"]
	replace := former != e.id
	if !found || !replace && state != "required" || replace && (unresolved(state) || state == "required") {
		return e.invalid("invalid former effect or effect state")
	}
	digest, err := IntentDigest(intent)
	if err != nil {
		return fmt.Errorf("%w: %w", e.invalid("hash intent"), err)
	}
	if replace {
		if state == "ready" {
			if err := e.put(former, "Effect", map[string]any{"state": "superseded", "superseded_by": e.id}, false); err != nil {
				return err
			}
		}
		updated := maps.Clone(policy)
		updated["effect"] = e.id
		if err := e.setSlot(work, slot, slots, updated); err != nil {
			return err
		}
	}
	data["work"], data["slot"], data["state"], data["intent_digest"] = work, slot, "ready", digest
	return e.put(e.id, "Effect", data, replace)
}

func (e *effectEdit) dispatch() error {
	data := e.attrs
	id := data["effect"].(string)
	effect, found := e.get(id, "Effect")
	if !found || effect["state"] != "ready" && effect["state"] != "confirmed_absent" || data["broker"] != Broker {
		return e.invalid("invalid effect, dispatch state or broker")
	}
	intent, _ := effect["intent"].(map[string]any)
	for _, key := range []string{"grant", "repository", "resource", "work"} {
		v, ok := intent[key].(string)
		if !ok {
			return e.invalid("invalid bound intent field " + key)
		}
		data[key] = v
	}
	data["state"] = "dispatching"
	data["repository_instance"], data["intent_digest"] = effect["repository_instance"], effect["intent_digest"]
	if err := e.put(e.id, "EffectAttempt", data, true); err != nil {
		return err
	}
	return e.put(id, "Effect", map[string]any{"state": "dispatching", "attempt": e.id, "observation": nil}, false)
}

func (e *effectEdit) observe() error {
	data := e.attrs
	effectID, attemptID := data["effect"].(string), data["attempt"].(string)
	effect, effectFound := e.get(effectID, "Effect")
	attempt, attemptFound := e.get(attemptID, "EffectAttempt")
	state, _ := data["state"].(string)
	if !effectFound || !attemptFound || attempt["effect"] != effectID || effect["attempt"] != attemptID ||
		!unresolved(attempt["state"]) || state != "pending" && state != "confirmed_happened" && state != "confirmed_absent" ||
		data["observer"] != Observer || !nonblank(data["reason"]) {
		return e.invalid("invalid observation fields or attempt")
	}
	data["work"] = effect["work"]
	if err := e.put(e.id, "Observation", data, true); err != nil {
		return err
	}
	values := map[string]any{"state": state, "observation": e.id, "reason": data["reason"]}
	if err := e.put(attemptID, "EffectAttempt", values, false); err != nil {
		return err
	}
	return e.put(effectID, "Effect", values, false)
}

func unresolved(state any) bool { return state == "dispatching" || state == "pending" }
