package view

import (
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/lookmanrays/purser/internal/kernel/codec"
)

type evaluation struct {
	basis   Basis
	reasons []Reason
	digest  string
	err     error
}

func (v *View) evaluateWork(id string, evaluated map[string]evaluation) evaluation {
	work := v.fields(id)
	children := v.children[id]
	criteria := v.obligations[id]
	support := v.graph.Issues(id, false)
	reasons := make([]Reason, 0, len(support))
	for _, issue := range support {
		reasons = append(reasons, Reason{Code: issue.Code, Refs: issue.Refs})
	}
	obligations := make([]any, 0, len(criteria))
	for _, oid := range criteria {
		if witness := v.obligationWitness(oid, work, len(support) == 0); witness != nil {
			obligations = append(obligations, witness)
		} else {
			reasons = append(reasons, Reason{Code: "missing_evidence", Refs: []string{oid}})
		}
	}

	witnesses := []any{}
	coverage, _ := work["coverage"].(map[string]any)
	if len(children) != 0 || coverage != nil {
		var missing []string
		witnesses, missing = v.coverageWitnesses(id, coverage, evaluated)
		if len(missing) != 0 {
			reasons = append(reasons, Reason{Code: "missing_coverage", Refs: missing})
		}
	} else if len(criteria) == 0 {
		reasons = append(reasons, Reason{Code: "missing_evidence", Refs: []string{id}})
	}
	if work["candidate"] == nil && (len(children) == 0 || text(work, "assignment") != "" || len(criteria) != 0) {
		reasons = append(reasons, Reason{Code: "missing_result", Refs: []string{id}})
	}

	effects := []any{}
	for _, effectID := range effectIDs(work) {
		effect := v.fields(effectID)
		intent, _ := effect["intent"].(map[string]any)
		if effect["state"] == "confirmed_happened" && intent["generation"] == work["generation"] &&
			intent["assignment"] == work["assignment"] && reflect.DeepEqual(intent["target"], work["candidate"]) {
			effects = append(effects, map[string]any{"effect": effectID, "observation": effect["observation"]})
		} else {
			reasons = append(reasons, Reason{Code: "effect_unresolved", Refs: []string{effectID}})
		}
	}
	decisions := []any{}
	for _, d := range v.graph.Decisions(id) {
		decisions = append(decisions, map[string]any{"id": d.ID, "revision": d.Revision})
	}
	childIDs := make([]any, len(children))
	for i, child := range children {
		childIDs[i] = child
	}
	out := evaluation{basis: Basis{
		"work": id, "generation": work["generation"], "candidate": copyObject(work["candidate"]),
		"coverage": copyObject(work["coverage"]), "children": childIDs, "witnesses": witnesses,
		"decisions": decisions, "obligations": obligations, "effects": effects,
	}}
	if len(reasons) != 0 {
		out.reasons = sortedReasons(reasons)
	} else {
		out.digest, out.err = codec.Hash(codec.TagOutcome, map[string]any(out.basis))
		if out.err != nil {
			out.err = fmt.Errorf("hash outcome for work %s at revision %d: %w", id, v.records[id].Changed, out.err)
		}
	}
	return out
}

func copyObject(value any) any {
	if obj, ok := value.(map[string]any); ok {
		return maps.Clone(obj)
	}
	return value
}

func (v *View) obligationWitness(id string, work map[string]any, supported bool) map[string]any {
	if !supported {
		return nil
	}
	obligation := v.fields(id)
	witness := map[string]any{"id": id, "version": obligation["version"], "run": nil, "evidence": nil, "waiver": nil}
	if waiver := text(obligation, "waiver"); waiver != "" {
		w := v.fields(waiver)
		if w["result"] == work["result"] && w["version"] == obligation["version"] {
			witness["waiver"] = waiver
			return witness
		}
	}
	run := text(obligation, "current_run")
	evidence := v.evidence[run]
	if run == "" || v.fields(run)["result"] != work["result"] || len(evidence) == 0 {
		return nil
	}
	for _, eid := range evidence {
		if v.fields(eid)["verdict"] != "pass" {
			return nil
		}
	}
	witness["run"], witness["evidence"] = run, evidence[0]
	return witness
}

func (v *View) coverageWitnesses(id string, coverage map[string]any, evaluated map[string]evaluation) ([]any, []string) {
	children := v.children[id]
	witnesses := []any{}
	if len(children) == 0 {
		return witnesses, []string{id}
	}
	var required int64
	switch coverage["kind"] {
	case "all":
		required = int64(len(children))
	case "any":
		required = 1
	case "k_of_n":
		required, _ = coverage["k"].(int64)
	default:
		return witnesses, children
	}
	var missing []string
	for _, child := range children {
		if digest, closed := v.closedOutcome(child, evaluated); closed {
			if int64(len(witnesses)) < required {
				witnesses = append(witnesses, map[string]any{"work": child, "outcome": digest})
			}
		} else {
			missing = append(missing, child)
		}
	}
	if required > 0 && int64(len(witnesses)) == required {
		return witnesses, nil
	}
	if len(missing) == 0 {
		missing = []string{id}
	}
	return witnesses, missing
}

func effectIDs(work map[string]any) []string {
	slots, _ := work["effect_slots"].(map[string]any)
	ids := make([]string, 0, len(slots))
	for _, item := range slots {
		slot, _ := item.(map[string]any)
		ids = append(ids, text(slot, "effect"))
	}
	slices.Sort(ids)
	return ids
}
