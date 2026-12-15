package view

import (
	"maps"
	"slices"
	"time"
)

// Reasons explains the current state of a record.
func (v *View) Reasons(id string, _ time.Time) []Reason {
	for row, found := v.records[id]; found; row, found = v.records[id] {
		fields := row.Fields
		commitment := v.fields(row.Commitment)
		if commitment["state"] == "proposed" {
			return v.activationReasons(row.Commitment)
		}
		switch row.Kind {
		case "Decision", "Assumption":
			switch fields["state"] {
			case "reconsidering", "invalidated":
				refs := []string{id}
				causes, _ := fields["causes"].([]any)
				for _, value := range causes {
					cause, _ := value.(string)
					refs = append(refs, cause, text(v.fields(cause), "assumption"))
				}
				return sortedReasons([]Reason{{Code: "invalidated_support", Refs: refs}})
			case "superseded":
				return []Reason{{Code: "superseded", Refs: []string{text(fields, "superseded_by")}}}
			default:
				return nil
			}
		case "Effect", "EffectAttempt":
			if fields["state"] == "dispatching" || fields["state"] == "pending" {
				related := "attempt"
				if _, exists := fields[related]; !exists {
					related = "effect"
				}
				return sortedReasons([]Reason{{Code: "effect_unresolved",
					Refs: []string{id, text(fields, related), text(fields, "observation")}}})
			}
		case "Observation":
			if assumption := text(fields, "assumption"); assumption != "" {
				id = assumption
				continue
			}
		case "DecisionOpinion":
			id = text(fields, "decision")
			continue
		}

		work := text(fields, "work")
		if row.Kind == "WorkItem" {
			work = id
		} else if work == "" {
			work = text(v.fields(text(fields, "run")), "work")
		}
		root := text(commitment, "root")
		if work == "" {
			work = root
		}
		out := v.evaluate(work, make(map[string]evaluation))
		if out.digest != "" && work == root && v.fields(work)["accepted_outcome"] != out.digest {
			return []Reason{{Code: "awaiting_acceptance", Refs: []string{work}}}
		}
		return out.reasons
	}
	return nil
}

func (v *View) activationReasons(commitment string) []Reason {
	var waiting []string
	for _, row := range v.records {
		if row.Kind == "Approval" && row.Commitment == commitment && row.Fields["state"] == "pending" {
			waiting = append(waiting, row.ID)
		}
	}
	if len(waiting) == 0 {
		waiting = []string{commitment}
	}
	slices.Sort(waiting)
	return []Reason{{Code: "awaiting_activation", Refs: waiting}}
}

func sortedReasons(items []Reason) []Reason {
	groups := make(map[string]map[string]struct{})
	for _, item := range items {
		refs := groups[item.Code]
		if refs == nil {
			refs = make(map[string]struct{})
			groups[item.Code] = refs
		}
		for _, ref := range item.Refs {
			if ref != "" {
				refs[ref] = struct{}{}
			}
		}
	}
	reasons := make([]Reason, 0, len(groups))
	for _, code := range slices.Sorted(maps.Keys(groups)) {
		reasons = append(reasons, Reason{Code: code, Refs: slices.Sorted(maps.Keys(groups[code]))})
	}
	return reasons
}
