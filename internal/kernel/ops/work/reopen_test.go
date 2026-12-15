package work

import (
	"cmp"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/impact"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/store"
	"github.com/lookmanrays/purser/internal/kernel/view"
)

func TestAC1_ConflictingEvidenceReopensClosedAncestors(t *testing.T) {
	defer guard(t)
	runReopenTrace(t, "reopen_ancestors")
}

func TestAC2_ReassignmentReopensSatisfiedCommitment(t *testing.T) {
	defer guard(t)
	runReopenTrace(t, "reopen_commitment")
}

func TestAC3_ChangedSupportOutcomesSettleAndFenceGenerations(t *testing.T) {
	defer guard(t)
	p := runReopenTrace(t, "support_transitions")
	graph := impact.New(p)
	for _, work := range p.ByKind("WorkItem") {
		if transition := graph.Transition(work.ID); transition != nil {
			t.Errorf("settled projection still needs a transition for %s: %+v", work.ID, transition)
		}
	}
}

func TestAC4_WorkOperatorsRejectUnmetSupport(t *testing.T) {
	defer guard(t)
	runReopenTrace(t, "support_refusals")
}

func TestAC5_ChangedSupportRecordsStaleWorkProposals(t *testing.T) {
	defer guard(t)
	runReopenTrace(t, "support_reads")
}

func TestAC6_AssignmentDispatchReceipts(t *testing.T) {
	defer guard(t)
	for _, name := range []string{"dispatch", "dispatch_support"} {
		t.Run(name, func(t *testing.T) {
			defer guard(t)
			runReopenTrace(t, name)
		})
	}
}

func TestAC7_SettleAfterDependencyAdded(t *testing.T) {
	defer guard(t)
	runReopenTrace(t, "settle_nonwork")
}

func runReopenTrace(t *testing.T, name string) projection.Projection {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "reopen", "traces.json"))
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := codec.DecodeObject(raw)
	if err != nil {
		t.Fatal(err)
	}
	steps, ok := fixture[name].([]any)
	if !ok || len(steps) == 0 {
		t.Fatalf("missing reference trace %q", name)
	}

	env := newWorkTestEnv(t)
	if err := env.reg.Register("DependencyAdded", 1, reopenDependencyAdded); err != nil {
		t.Fatal(err)
	}
	env.activateCommitment(t)

	for _, rawStep := range steps {
		step := rawStep.(map[string]any)
		runReopenStep(t, env, step)
	}

	snapshot := env.snapshot(t)
	replayed, err := env.store.Replay(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(replayed, snapshot) {
		t.Fatal("replay did not reproduce the materialized snapshot")
	}
	return replayed.Projection
}

func runReopenStep(t *testing.T, env *workTestEnv, step map[string]any) {
	t.Helper()
	label := step["label"].(string)
	before := env.snapshot(t)
	wantEvents := reopenEventSpecs(step["events"].([]any))
	if prop, ok := step["proposal"].(map[string]any); ok {
		binding := reopenBinding(t, step["binding"].(map[string]any))
		receipt, err := env.admit(t, binding, prop)
		if err != nil {
			t.Fatalf("%s: admit: %v", label, err)
		}
		want := step["receipt"].(map[string]any)
		assertReceiptEquals(t, receipt, parityReceipt{
			ActorID:     want["actor_id"].(string),
			ProposalID:  want["proposal_id"].(string),
			Digest:      want["digest"].(string),
			Disposition: want["disposition"].(string),
			Code:        want["code"].(string),
			Details:     want["details"].(map[string]any),
			Revision:    want["revision"].(int64),
		})
	} else {
		appendReopenEvents(t, env, before, step, wantEvents)
	}

	after := env.snapshot(t)
	events, err := env.store.Events(before.Revision+1, after.Revision)
	if err != nil {
		t.Fatalf("%s: read stored events: %v", label, err)
	}
	if len(events) != len(wantEvents) {
		t.Fatalf("%s: batch events = %v, want %v", label, reopenKinds(events), reopenSpecKinds(wantEvents))
	}
	for i, event := range events {
		got := codec.EventSpec{Type: event.Type, EventVersion: event.EventVersion, Data: event.Data}
		if !reflect.DeepEqual(got, wantEvents[i]) || event.BatchStart != before.Revision+1 ||
			event.BatchSize != int64(len(events)) || event.Revision != before.Revision+int64(i)+1 {
			t.Fatalf("%s: event %d = %+v, want %+v in a single batch starting at %d",
				label, i, event, wantEvents[i], before.Revision+1)
		}
	}
	if invalid, ok := step["invalid_transitions"].([]any); ok {
		checkRejectedSupportTransitions(t, env.reg, before.Projection, events, invalid)
	}

	reopenChanges(t, label, before.Revision, after.Projection, step)
}

func reopenEventSpecs(rows []any) []codec.EventSpec {
	events := make([]codec.EventSpec, 0, len(rows))
	for _, row := range rows {
		event := row.(map[string]any)
		events = append(events, codec.EventSpec{
			Type: event["type"].(string), EventVersion: event["event_version"].(int64),
			Data: event["data"].(map[string]any),
		})
	}
	return events
}

func reopenBinding(t *testing.T, raw map[string]any) gate.Binding {
	t.Helper()
	b := gate.Binding{
		ActorID: raw["actor_id"].(string), Role: raw["role"].(string), PrincipalID: raw["principal_id"].(string),
	}
	if scope, ok := raw["commitment"].(string); ok {
		b.Commitment = &scope
	}
	if assignment, ok := raw["assignment"].(string); ok {
		b.Assignment = &assignment
	}
	if witness, ok := raw["witness"].(map[string]any); ok {
		setWitness(t, &b, &gate.Witness{
			Candidate:   witness["candidate"].(map[string]any),
			Definition:  []byte(witness["definition"].(string)),
			Environment: []byte(witness["environment"].(string)),
			Artifact:    []byte(witness["artifact"].(string)),
		})
	}
	return b
}

func appendReopenEvents(t *testing.T, env *workTestEnv, before store.Snapshot, step map[string]any, want []codec.EventSpec) {
	t.Helper()
	input := reopenEventSpecs(step["input_events"].([]any))
	events := input
	owner := env.ownerBinding()
	if step["settle"].(bool) {
		original, err := before.Projection.Checksum()
		if err != nil {
			t.Fatal(err)
		}
		events, err = Settle(env.reg, gate.Tentative{
			Projection: before.Projection, Revision: before.Revision, At: env.clockTime,
			Binding: owner, Commitment: closureCommitment, Artifacts: env.artifacts,
		}, input)
		if err != nil {
			t.Fatalf("settle %v: %v", reopenSpecKinds(input), err)
		}
		if !reflect.DeepEqual(events, want) {
			t.Fatalf("settled events = %+v, want %+v", events, want)
		}
		current, err := before.Projection.Checksum()
		if err != nil || current != original {
			t.Fatalf("Settle changed its input projection: %s to %s, error %v", original, current, err)
		}
	}
	_, _, err := env.store.Transact(owner.ActorID, step["proposal_id"].(string),
		func() time.Time { return env.clockTime },
		func(store.Snapshot, time.Time) ([]codec.EventSpec, error) { return events, nil })
	if err != nil {
		t.Fatalf("%s: append fixture events: %v", step["label"], err)
	}
}

func reopenChanges(t *testing.T, label string, before int64, after projection.Projection, step map[string]any) {
	t.Helper()
	want, err := projection.FromMap(map[string]any{
		"records": step["records"], "receipts": []any{}, "edges": step["edges"],
	})
	if err != nil {
		t.Fatalf("%s: invalid reference rows: %v", label, err)
	}
	records := slices.DeleteFunc(slices.Clone(after.Records), func(r projection.Record) bool { return r.Changed <= before })
	edges := slices.DeleteFunc(slices.Clone(after.Edges), func(e projection.Edge) bool { return e.Changed <= before })
	if !slices.EqualFunc(records, want.Records, func(a, b projection.Record) bool { return reflect.DeepEqual(a, b) }) {
		t.Fatalf("%s: changed records = %+v, want %+v", label, records, want.Records)
	}
	if !slices.Equal(edges, want.Edges) {
		t.Fatalf("%s: changed edges = %+v, want %+v", label, edges, want.Edges)
	}
}

func checkRejectedSupportTransitions(t *testing.T, reg *projection.Registry, before projection.Projection, events []codec.Event, invalid []any) {
	t.Helper()
	tentative, _, err := reg.Apply(before, events[0])
	if err != nil {
		t.Fatal(err)
	}
	want, err := tentative.Checksum()
	if err != nil {
		t.Fatal(err)
	}
	for _, probe := range invalid {
		fixture := probe.(map[string]any)
		forged := events[1]
		forged.Data = fixture["data"].(map[string]any)
		after, changes, err := reg.Apply(tentative, forged)
		requireErrorCode(t, err, fixture["code"].(string))
		got, err := after.Checksum()
		if err != nil || got != want || !reflect.DeepEqual(changes, projection.Changes{}) {
			t.Fatalf("rejected transition changed the projection: checksum %s, changes %+v, error %v", got, changes, err)
		}
	}
}

// reopenDependencyAdded folds the reference's non-work input over the WorkItem
// dependencies used by these fixtures. It never runs settlement.
func reopenDependencyAdded(p projection.Projection, data map[string]any, revision, _ int64) (projection.Projection, projection.Changes, error) {
	id := data["id"].(string)
	support := data["support"].(string)
	scope := data["commitment"].(string)
	source, sourceExists := p.Record(id)
	target, targetExists := p.Record(support)
	graph := impact.New(p)
	if !sourceExists || !targetExists || source.Kind != "WorkItem" || target.Kind != "WorkItem" ||
		source.Commitment != scope || target.Commitment != scope || slices.Contains(graph.Outgoing(id), support) {
		return p, projection.Changes{}, &codec.Error{Code: "integrity_error", Revision: revision}
	}

	edge := projection.Edge{Kind: "depends_on", FromID: id, ToID: support, Changed: revision}
	edges := append(slices.Clone(p.Edges), edge)
	slices.SortFunc(edges, func(a, b projection.Edge) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.FromID, b.FromID), cmp.Compare(a.ToID, b.ToID))
	})
	next := projection.Projection{Records: slices.Clone(p.Records), Receipts: p.Receipts, Edges: edges}
	changes := projection.Changes{Edges: []projection.Edge{edge}}
	affected := graph.Affected(id)
	v := view.New(p)
	for i, row := range next.Records {
		if row.ID != id && !slices.Contains(affected, row.ID) {
			continue
		}
		fields := row.Fields
		assignment, _ := fields["assignment"].(string)
		structural, _ := fields["structural_supports"].(map[string]any)
		stale := assignment != "" || fields["state"] == "closed" || len(structural) > 0
		if !stale && (fields["coverage"] != nil || len(p.EdgesTo("child_of", row.ID)) > 0) {
			outcome, err := v.Outcome(row.ID)
			if err != nil {
				return p, projection.Changes{}, err
			}
			stale = outcome != ""
		}
		if row.ID != id && !stale {
			continue
		}
		row.Changed = revision
		if stale {
			row.Fields = maps.Clone(fields)
			causes, _ := fields["causes"].([]any)
			row.Fields["causes"] = reopenCauses(causes, support)
			row.Fields["state"] = "stale"
			row.Fields["closed_outcome"] = nil
			row.Fields["accepted_outcome"] = nil
		}
		next.Records[i] = row
		changes.Records = append(changes.Records, row.ID)
	}
	return next, changes, nil
}

func reopenCauses(prior []any, support string) []any {
	causes := []string{support}
	for _, cause := range prior {
		causes = append(causes, cause.(string))
	}
	slices.Sort(causes)
	result := make([]any, 0, len(causes))
	for _, cause := range slices.Compact(causes) {
		result = append(result, cause)
	}
	return result
}

func reopenKinds(events []codec.Event) []string {
	var kinds []string
	for _, event := range events {
		kinds = append(kinds, event.Type)
	}
	return kinds
}

func reopenSpecKinds(events []codec.EventSpec) []string {
	var kinds []string
	for _, event := range events {
		kinds = append(kinds, event.Type)
	}
	return kinds
}
