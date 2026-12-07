package view_test

import (
	"slices"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/view"
)

func TestReasonsExplainActivationAndLinkedRecords(t *testing.T) {
	commitment := map[string]any{"state": "active", "root": "W"}
	p := projection.Projection{Records: []projection.Record{
		{ID: "A", Kind: "Assumption", Commitment: "C", Fields: map[string]any{"state": "invalidated", "causes": []any{"Obs-A"}}},
		{ID: "Approval-foreign", Kind: "Approval", Commitment: "C-foreign", Fields: map[string]any{"state": "pending"}},
		{ID: "C", Kind: "Commitment", Commitment: "C", Fields: commitment},
		{ID: "D", Kind: "Decision", Commitment: "C", Fields: map[string]any{"state": "reconsidering", "causes": []any{"Obs-A"}}},
		{ID: "D-old", Kind: "Decision", Commitment: "C", Fields: map[string]any{"state": "superseded", "superseded_by": "D"}},
		{ID: "Effect-A", Kind: "Effect", Commitment: "C", Fields: map[string]any{"state": "dispatching", "attempt": "Attempt-A"}},
		{ID: "Obs-A", Kind: "Observation", Commitment: "C", Fields: map[string]any{"assumption": "A"}},
		{ID: "Opinion-A", Kind: "DecisionOpinion", Commitment: "C", Fields: map[string]any{"decision": "D-old"}},
		{ID: "W", Kind: "WorkItem", Commitment: "C", Fields: map[string]any{"generation": int64(1), "state": "open"}},
	}}
	check := func(v *view.View, id, code string, refs ...string) {
		t.Helper()
		want := []view.Reason{{Code: code, Refs: refs}}
		if got := v.Reasons(id, time.Time{}); !equalReasons(got, want) {
			t.Errorf("Reasons(%s) = %+v, want %+v", id, got, want)
		}
	}
	active := view.New(p)
	check(active, "Obs-A", "invalidated_support", "A", "Obs-A")
	check(active, "D", "invalidated_support", "A", "D", "Obs-A")
	check(active, "Opinion-A", "superseded", "D")
	check(active, "Effect-A", "effect_unresolved", "Attempt-A", "Effect-A")

	commitment["state"] = "proposed"
	check(view.New(p), "W", "awaiting_activation", "C")
	p.Records = append(slices.Clone(p.Records),
		projection.Record{ID: "Approval-B", Kind: "Approval", Commitment: "C", Fields: map[string]any{"state": "pending"}},
		projection.Record{ID: "Approval-A", Kind: "Approval", Commitment: "C", Fields: map[string]any{"state": "pending"}},
	)
	check(view.New(p), "W", "awaiting_activation", "Approval-A", "Approval-B")
}
