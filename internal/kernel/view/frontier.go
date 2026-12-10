package view

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/projection"
)

// FrontierItem is one q10 row, ordered by (Action, Subject). Subject is the record
// the action is about: a work item, approval, obligation, run, observation,
// decision or effect.
type FrontierItem struct {
	Action  string // assign, execute, observe, verify, rework, reconsider, authorize_dispatch, reconcile, evaluate_close, principal_approve, principal_accept
	Subject string
}

// Frontier returns the typed q10 rows.
func (v *View) Frontier(at time.Time) []FrontierItem {
	return v.frontier(at, make(map[string]evaluation))
}

func (v *View) frontier(at time.Time, evaluated map[string]evaluation) []FrontierItem {
	observations := make(map[string][]string)
	for _, row := range v.records {
		if run := text(row.Fields, "run"); row.Kind == "Observation" && run != "" {
			observations[run] = append(observations[run], row.ID)
		}
	}

	actions := make(map[FrontierItem]struct{})
	add := func(action, subject string) {
		actions[FrontierItem{Action: action, Subject: subject}] = struct{}{}
	}
	for id, row := range v.records {
		commitment := v.fields(row.Commitment)
		active := commitment["state"] == "active"
		switch row.Kind {
		case "WorkItem":
			if active {
				if action := v.workAction(row, text(commitment, "root"), evaluated); action != "" {
					add(action, id)
				}
			}
		case "Obligation":
			if active {
				v.addObligationActions(row, observations, add)
			}
		case "Decision":
			if active && row.Fields["state"] == "reconsidering" {
				add("reconsider", id)
			}
		case "Effect":
			if Unresolved(text(row.Fields, "state")) {
				add("reconcile", id)
			} else if v.Dispatchable(row.Fields, at) == "" {
				add("authorize_dispatch", id)
			}
		case "Approval":
			if row.Fields["state"] == "pending" {
				add("principal_approve", id)
			}
		}
	}
	frontier := make([]FrontierItem, 0, len(actions))
	frontier = slices.AppendSeq(frontier, maps.Keys(actions))
	slices.SortFunc(frontier, func(a, b FrontierItem) int {
		return cmp.Or(cmp.Compare(a.Action, b.Action), cmp.Compare(a.Subject, b.Subject))
	})
	return frontier
}

func (v *View) workAction(row projection.Record, root string, evaluated map[string]evaluation) string {
	id, f := row.ID, row.Fields
	if _, closed := v.closedOutcome(id, evaluated); closed {
		return ""
	}
	if f["state"] == "stale" {
		return "rework"
	}
	if len(v.graph.Issues(id, false)) != 0 {
		return ""
	}
	if v.evaluate(id, evaluated).digest != "" {
		if root == id {
			return "principal_accept"
		}
		return "evaluate_close"
	}
	if text(f, "assignment") != "" {
		if text(f, "result") == "" {
			return "execute"
		}
	} else if len(v.children[id]) == 0 || len(v.obligations[id]) != 0 {
		return "assign"
	}
	return ""
}

func (v *View) addObligationActions(row projection.Record, observations map[string][]string, add func(string, string)) {
	workID := text(row.Fields, "work")
	if len(v.graph.Issues(workID, false)) != 0 {
		return
	}
	state, _ := v.obligationStatus(row.ID, true)
	switch state {
	case "open":
		result := text(v.fields(workID), "result")
		if result == "" {
			return
		}
		run := text(row.Fields, "current_run")
		switch {
		case run == "" || v.fields(run)["result"] != result:
			add("observe", row.ID)
		case len(observations[run]) == 0:
			add("observe", run)
		default:
			for _, observation := range observations[run] {
				add("verify", observation)
			}
		}
	case "conflict", "failed", "inconclusive":
		add("rework", workID)
	}
}
