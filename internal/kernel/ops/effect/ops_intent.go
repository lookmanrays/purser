package effect

import (
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/projection"
)

func (a admission) bindIntent(id string, intent map[string]any, prior projection.Record) (gate.Outcome, error) {
	if intent["commitment"] != a.Commitment {
		return refused("forbidden")
	}
	assignment := a.get(text(intent, "assignment"), "Assignment")
	if assignment == nil {
		return refused("not_found")
	}
	if assignment["executor"] != a.Binding.ActorID {
		return refused("forbidden")
	}
	work := a.get(text(intent, "work"), "WorkItem")
	if work == nil {
		return refused("not_found")
	}
	if prior.Kind != "" && prior.Kind != "Effect" {
		return refused("id_exists")
	}
	if old := object(prior.Fields, "intent"); old != nil {
		if !reflect.DeepEqual(old, intent) {
			return refused("intent_conflict")
		}
		return gate.Outcome{Details: map[string]any{"effect": id, "state": prior.Fields["state"]}}, nil
	}
	proof := a.Binding.GitPreparation
	if proof == nil {
		return refused("witness_mismatch")
	}
	digest, err := IntentDigest(intent)
	if err != nil {
		return gate.Outcome{}, fmt.Errorf("hash intent for effect %s: %w", id, err)
	}
	if proof.IntentDigest != digest {
		return refused("witness_mismatch")
	}
	if code := a.view.LiveAuthority(intent, proof.RepositoryInstance, proof.ChangedPaths, a.At); code != "" {
		return refused(code)
	}
	formerID := text(slotOf(work, text(intent, "slot")), "effect")
	former := a.get(formerID, "Effect")
	if former == nil {
		return refused("not_found")
	}
	if formerID != id {
		if prior.Kind != "" {
			return refused("id_exists")
		}
		if !a.replaceable(former, intent) {
			return refused("slot_occupied")
		}
	}

	paths := make([]any, len(proof.ChangedPaths))
	for i, path := range proof.ChangedPaths {
		paths[i] = path
	}
	data := map[string]any{
		"id": id, "commitment": a.Commitment, "intent": intent,
		"repository_instance": proof.RepositoryInstance, "changed_paths": paths,
	}
	return emitted("EffectIntentBound", data, map[string]any{"effect": id, "state": "ready"}), nil
}

func (a admission) replaceable(former, intent map[string]any) bool {
	old := object(former, "intent")
	if old == nil || unresolved(former["state"]) {
		return false
	}
	renamed := maps.Clone(old)
	renamed["effect"] = intent["effect"]
	if reflect.DeepEqual(renamed, intent) {
		return false
	}
	switch former["state"] {
	case "confirmed_happened":
		return old["generation"] != intent["generation"]
	case "ready":
		paths, _ := stringList(former["changed_paths"])
		return a.view.LiveAuthority(old, text(former, "repository_instance"), paths, a.At) != ""
	default:
		return true
	}
}

func (a admission) authorize(id string, op map[string]any) (gate.Outcome, error) {
	effect := a.get(text(op, "effect"), "Effect")
	if effect == nil {
		return refused("not_found")
	}
	if code := a.view.Dispatchable(effect, a.At); code != "" {
		return refused(code)
	}
	proof := a.Binding.GitPreparation
	paths, _ := stringList(effect["changed_paths"])
	if proof.IntentDigest != effect["intent_digest"] || proof.RepositoryInstance != effect["repository_instance"] ||
		!slices.Equal(proof.ChangedPaths, paths) {
		return refused("witness_mismatch")
	}
	data := a.eventData(op)
	data["broker"], data["authorized_at"] = a.Binding.ActorID, codec.FormatTime(a.At)
	details := map[string]any{
		"effect": op["effect"], "attempt": id, "intent_digest": effect["intent_digest"], "state": "dispatching",
	}
	return emitted("EffectDispatchAuthorized", data, details), nil
}

func (a admission) reconcile(op map[string]any) (gate.Outcome, error) {
	effect := a.get(text(op, "effect"), "Effect")
	attemptID := text(op, "attempt")
	attempt := a.get(attemptID, "EffectAttempt")
	if effect == nil || attempt == nil {
		return refused("not_found")
	}
	if attempt["effect"] != op["effect"] || effect["attempt"] != attemptID || !unresolved(attempt["state"]) {
		return refused("invalid_transition")
	}
	report := a.Binding.GitObservation
	if !Observes(*report, effect, attemptID) {
		return refused("witness_mismatch")
	}
	if a.Artifacts == nil {
		return gate.Outcome{}, &codec.Error{Code: "unavailable", Detail: "no artifact store for Git observation"}
	}
	raw, err := codec.Encode(report.Object())
	if err != nil {
		return gate.Outcome{}, fmt.Errorf("encode Git observation for %s: %w", attemptID, err)
	}
	digest, err := a.Artifacts.Put(raw)
	if err != nil {
		return gate.Outcome{}, fmt.Errorf("retain Git observation for %s: %w", attemptID, err)
	}
	data := a.eventData(op)
	data["observer"], data["state"], data["reason"], data["artifact_sha256"] = a.Binding.ActorID, report.State, report.Reason, digest
	return emitted("GitEffectObserved", data, map[string]any{
		"effect": op["effect"], "attempt": attemptID, "state": report.State,
	}), nil
}
