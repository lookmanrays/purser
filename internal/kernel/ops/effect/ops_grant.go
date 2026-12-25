package effect

import "github.com/lookmanrays/purser/internal/kernel/gate"

type grantRequester struct{ operator }

func (grantRequester) Approve(t gate.Tentative, request map[string]any) (gate.Outcome, error) {
	a := admission{Tentative: t}
	if code := a.commitmentStatus(); code != "" {
		return refused(code)
	}
	if code := a.checkGrant(request); code != "" {
		return refused(code)
	}
	data := a.eventData(request)
	data["principal"] = t.Binding.ActorID
	return emitted("GrantIssued", data, nil), nil
}

func (a admission) checkGrant(op map[string]any) string {
	work := a.get(text(op, "work"), "WorkItem")
	if work == nil {
		return "not_found"
	}
	slot := slotOf(work, text(op, "slot"))
	if slot == nil || op["repository"] != slot["repository"] || op["resource"] != slot["resource"] ||
		!pathsSubset(op["paths"], slot["paths"]) {
		return "scope_mismatch"
	}
	id := text(op, "assignment")
	if _, found := a.Projection.Record(id); found {
		assignment := a.get(id, "Assignment")
		if assignment == nil {
			return "not_found"
		}
		if assignment["executor"] != op["grantee"] || assignment["work"] != op["work"] ||
			work["assignment"] != id || assignment["generation"] != op["generation"] {
			return "scope_mismatch"
		}
	} else {
		generation, _ := work["generation"].(int64)
		if text(work, "assignment") != "" {
			generation++
		}
		if a.Binding.Role == "executor" || op["generation"] != generation {
			return "scope_mismatch"
		}
	}
	if a.get(a.Commitment, "Commitment")["state"] != "active" {
		return "invalid_transition"
	}
	return ""
}

func (a admission) revoke(id string, op map[string]any) (gate.Outcome, error) {
	grant := a.get(id, "AuthorityGrant")
	if grant == nil {
		return refused("not_found")
	}
	if grant["state"] == "revoked" {
		return refused("already_decided")
	}
	inFlight := make([]any, 0)
	// Projection records are sorted by ID.
	for _, row := range a.Projection.Records {
		if row.Kind == "EffectAttempt" && row.Fields["grant"] == id && unresolved(row.Fields["state"]) {
			inFlight = append(inFlight, row.ID)
		}
	}
	data := a.eventData(op)
	data["principal"], data["in_flight"] = a.Binding.ActorID, inFlight
	return emitted("GrantRevoked", data, nil), nil
}
