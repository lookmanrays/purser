package view

import (
	"cmp"
	"maps"
	"slices"
	"time"
)

// Answers returns the q01 through q10 status answers.
func (v *View) Answers(at time.Time) map[string]any {
	evaluated := make(map[string]evaluation)
	rows := map[string][]any{
		"q01": {}, "q02": {}, "q03": {}, "q04": {}, "q05": {},
		"q06": {}, "q07": {}, "q08": {}, "q09": {}, "q10": {},
	}
	for _, id := range slices.Sorted(maps.Keys(v.records)) {
		record := v.records[id]
		f := record.Fields
		switch record.Kind {
		case "Commitment":
			if f["state"] == "active" {
				rows["q01"] = append(rows["q01"], map[string]any{
					"commitment": id, "principal": f["principal"],
				})
			}
			rows["q09"] = append(rows["q09"], map[string]any{
				"commitment": id, "root": f["root"], "missing": statusReasons(v.statusWorkReasons(text(f, "root"), at, evaluated)),
			})
		case "WorkItem":
			rows["q02"] = append(rows["q02"], map[string]any{
				"work": id, "state": f["state"], "generation": f["generation"], "candidate": copyObject(f["candidate"]),
			})
			rows["q08"] = append(rows["q08"], map[string]any{
				"work": id, "reasons": statusReasons(v.statusWorkReasons(id, at, evaluated)),
			})
		case "Decision":
			if f["state"] != "superseded" {
				support, _ := stringList(f["support"])
				rows["q03"] = append(rows["q03"], map[string]any{
					"decision": id, "state": f["state"], "support": append([]string{}, support...),
				})
			}
		case "Assumption":
			if f["state"] == "invalidated" {
				affected, _ := stringList(f["affected"])
				rows["q04"] = append(rows["q04"], map[string]any{
					"assumption": id, "affected": append([]string{}, affected...),
				})
			}
		case "AuthorityGrant":
			rows["q05"] = append(rows["q05"], map[string]any{
				"grant": id, "commitment": record.Commitment, "grantee": f["grantee"], "capability": f["capability"],
				"resource": f["resource"], "expires_at": f["expires_at"], "state": GrantState(f, at),
			})
		case "Effect":
			if Unresolved(text(f, "state")) {
				rows["q06"] = append(rows["q06"], map[string]any{
					"effect": id, "attempt": f["attempt"], "state": f["state"],
				})
			}
		case "Obligation":
			supported := len(v.graph.Issues(text(f, "work"), false)) == 0
			state, evidence := v.obligationStatus(id, supported)
			rows["q07"] = append(rows["q07"], map[string]any{
				"obligation": id, "work": f["work"], "version": f["version"], "state": state, "evidence": evidence,
			})
		}
	}
	for _, item := range v.frontier(at, evaluated) {
		rows["q10"] = append(rows["q10"], map[string]any{"action": item.Action, "subject": item.Subject})
	}
	answers := make(map[string]any, len(rows))
	for question, answer := range rows {
		answers[question] = answer
	}
	return answers
}

// statusWorkReasons reuses outcome evaluation across the work and root rows.
func (v *View) statusWorkReasons(id string, at time.Time, evaluated map[string]evaluation) []Reason {
	row := v.records[id]
	commitment := v.fields(row.Commitment)
	if row.Kind != "WorkItem" || commitment["state"] == "proposed" {
		return v.Reasons(id, at)
	}
	out := v.evaluate(id, evaluated)
	if out.digest != "" && text(commitment, "root") == id && row.Fields["accepted_outcome"] != out.digest {
		return []Reason{{Code: "awaiting_acceptance", Refs: []string{id}}}
	}
	return out.reasons
}

func statusReasons(reasons []Reason) []any {
	rows := make([]any, 0, len(reasons))
	for _, reason := range reasons {
		rows = append(rows, map[string]any{"code": reason.Code, "refs": append([]string{}, reason.Refs...)})
	}
	return rows
}

func (v *View) obligationStatus(id string, supported bool) (string, []string) {
	obligation := v.fields(id)
	work := v.fields(text(obligation, "work"))
	if !supported {
		return "open", []string{}
	}
	if witness := v.obligationWitness(id, work, supported); witness != nil {
		if waiver := text(witness, "waiver"); waiver != "" {
			return "waived", []string{waiver}
		}
		return "passed", []string{text(witness, "evidence")}
	}

	run := text(obligation, "current_run")
	if run == "" || v.fields(run)["result"] != work["result"] {
		return "open", []string{}
	}
	evidence := v.evidence[run]
	if len(evidence) == 0 {
		return "open", []string{}
	}
	verdict := text(v.fields(evidence[0]), "verdict")
	for _, id := range evidence[1:] {
		if text(v.fields(id), "verdict") != verdict {
			return "conflict", []string{}
		}
	}
	switch verdict {
	case "fail":
		return "failed", []string{}
	case "inconclusive":
		return "inconclusive", []string{}
	default:
		return "open", []string{}
	}
}

// Capability is one active grant the work's current executor holds, in grant-ID order.
type Capability struct {
	Grant              string
	Slot               string
	Capability         string
	Repository         string
	RepositoryInstance string
	Resource           string
	Paths              []string
	ExpiresAt          string
}

// Capabilities lists the work's active grants for its assignment, generation and executor.
func (v *View) Capabilities(workID string, at time.Time) []Capability {
	capabilities := []Capability{}
	work := v.fields(workID)
	assignment := text(work, "assignment")
	executor := text(v.fields(assignment), "executor")
	if executor == "" {
		return capabilities
	}
	for _, row := range v.records {
		f := row.Fields
		if row.Kind != "AuthorityGrant" || f["work"] != workID ||
			f["assignment"] != assignment || f["generation"] != work["generation"] ||
			GrantState(f, at) != "active" || f["grantee"] != executor {
			continue
		}
		paths, _ := stringList(f["paths"])
		capabilities = append(capabilities, Capability{
			Grant: row.ID, Slot: text(f, "slot"), Capability: text(f, "capability"),
			Repository: text(f, "repository"), RepositoryInstance: text(f, "repository_instance"),
			Resource: text(f, "resource"), Paths: paths, ExpiresAt: text(f, "expires_at"),
		})
	}
	slices.SortFunc(capabilities, func(a, b Capability) int { return cmp.Compare(a.Grant, b.Grant) })
	return capabilities
}
