package work

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/projection"
)

func TestWorkAssignedCapturesDirectSupportOutcomes(t *testing.T) {
	reg := projection.Base()
	if err := RegisterEvents(reg); err != nil {
		t.Fatal(err)
	}
	p := projection.Projection{
		Records: []projection.Record{
			{ID: "A-prior", Kind: "Assignment", Commitment: "C-work", Fields: map[string]any{"state": "current"}},
			{ID: "D-support", Kind: "Decision", Commitment: "C-work"},
			{ID: "W-blocker", Kind: "WorkItem", Commitment: "C-work", Fields: map[string]any{"state": "open"}},
			{ID: "W-support", Kind: "WorkItem", Commitment: "C-work", Fields: map[string]any{
				"state": "closed", "closed_outcome": codec.ZeroHash,
			}},
			{ID: "W-work", Kind: "WorkItem", Commitment: "C-work", Fields: map[string]any{
				"state": "stale", "assignment": "A-prior", "causes": []any{"W-support"},
			}},
		},
		Edges: []projection.Edge{
			{Kind: "depends_on", FromID: "D-support", ToID: "W-blocker"},
			{Kind: "depends_on", FromID: "W-work", ToID: "D-support"},
			{Kind: "depends_on", FromID: "W-work", ToID: "W-support"},
		},
	}
	event := codec.Event{
		Type: "WorkAssigned", EventVersion: 1, Revision: 42,
		Data: map[string]any{
			"id": "A-next", "commitment": "C-work", "work": "W-work", "executor": "executor", "generation": int64(2),
		},
	}
	next, changes, err := reg.Apply(p, event)
	if err != nil {
		t.Fatal(err)
	}
	prior, _ := next.Record("A-prior")
	assignment, _ := next.Record("A-next")
	work, _ := next.Record("W-work")
	if prior.Fields["state"] != "superseded" || assignment.Fields["state"] != "current" ||
		work.Fields["state"] != "assigned" || !reflect.DeepEqual(work.Fields["causes"], []any{}) {
		t.Fatalf("bad reassignment: prior %v, next %v, work %v", prior.Fields, assignment.Fields, work.Fields)
	}
	if got := assignment.Fields["work_supports"]; !reflect.DeepEqual(got, map[string]any{"W-support": codec.ZeroHash}) {
		t.Fatalf("work_supports = %v, want only the direct WorkItem's outcome", got)
	}
	original, _ := p.Record("A-prior")
	if _, exists := p.Record("A-next"); exists || original.Fields["state"] != "current" {
		t.Fatal("successful reassignment changed the input projection")
	}
	if !slices.Equal(changes.Records, []string{"A-prior", "A-next", "W-work"}) {
		t.Fatalf("changed records = %v", changes.Records)
	}

	p.Edges = slices.Insert(p.Edges, 2, projection.Edge{Kind: "depends_on", FromID: "W-work", ToID: "W-blocker"})
	before, err := p.Checksum()
	if err != nil {
		t.Fatal(err)
	}
	rejected, changes, err := reg.Apply(p, event)
	var integrity *codec.Error
	if !errors.As(err, &integrity) || integrity.Code != "integrity_error" || integrity.Revision != event.Revision {
		t.Fatalf("unclosed support: got %v, want integrity_error at revision %d", err, event.Revision)
	}
	after, err := rejected.Checksum()
	if err != nil || before != after || len(changes.Records) != 0 {
		t.Fatalf("rejected reassignment changed projection: %s -> %s, changes %v, error %v", before, after, changes, err)
	}
}
