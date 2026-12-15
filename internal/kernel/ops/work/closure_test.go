package work

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/view"
	"github.com/lookmanrays/purser/internal/testvectors"
)

const (
	closureCommitment = "C-notify"
	closureRoot       = "W-root"
	closureLeaf       = "W1"
)

type closureFixture struct {
	env     *workTestEnv
	planner gate.Binding
	closer  gate.Binding
	owner   gate.Binding
	proof   *workParity
	next    int
}

func newClosureFixture(t *testing.T) *closureFixture {
	t.Helper()
	env := newWorkTestEnv(t)
	env.activateCommitment(t)
	return &closureFixture{
		env:     env,
		planner: env.roleBinding("planner", "planner:test", closureCommitment, nil),
		closer:  env.roleBinding("closure", "closure:test", closureCommitment, nil),
		owner:   env.ownerBinding(),
		proof:   readParity(t),
	}
}

func (f *closureFixture) send(t *testing.T, binding gate.Binding, code string, op map[string]any) projection.Receipt {
	t.Helper()
	before := f.env.snapshot(t)
	f.next++
	id := fmt.Sprintf("p-closure-%d", f.next)
	receipt, err := f.env.admitOp(t, binding, closureCommitment, id, before.Revision, op)
	if err != nil {
		t.Fatalf("%v: %v", op, err)
	}
	disposition := "admitted"
	if code != "ok" {
		disposition = "rejected"
	}
	if receipt.Code != code || receipt.Disposition != disposition {
		t.Fatalf("%v = (%s, %s, %v), want (%s, %s)", op, receipt.Disposition, receipt.Code, receipt.Details, disposition, code)
	}
	if disposition == "rejected" {
		after := f.env.snapshot(t)
		if receipt.Revision != before.Revision+1 || after.Revision != receipt.Revision ||
			!reflect.DeepEqual(before.Projection.Records, after.Projection.Records) ||
			!reflect.DeepEqual(before.Projection.Edges, after.Projection.Edges) {
			t.Fatalf("%v modified the domain projection or appended more than its rejected receipt", op)
		}
	}
	return receipt
}

func (f *closureFixture) child(t *testing.T) {
	t.Helper()
	f.send(t, f.planner, "ok", map[string]any{"op": OpWorkCreate, "id": closureLeaf, "parent": closureRoot, "title": closureLeaf})
}

func (f *closureFixture) criterion(t *testing.T, id, workID string) projection.Receipt {
	t.Helper()
	return f.send(t, f.owner, "ok", map[string]any{
		"op": OpObligationSet, "id": id, "work": workID, "title": id, "version": int64(1),
		"observer": "observer:test", "verifier": "verifier:test",
		"definition_sha256": f.proof.DefinitionSHA256, "environment_sha256": f.proof.EnvironmentSHA256,
	})
}

func (f *closureFixture) submit(t *testing.T, workID string, candidate map[string]any) {
	t.Helper()
	const executor = "executor:test"
	f.send(t, f.planner, "ok", map[string]any{
		"op": OpWorkAssign, "id": "AS-prefs", "work": workID, "executor": executor,
	})
	binding := f.env.roleBinding("executor", executor, closureCommitment, strPtr("AS-prefs"))
	f.send(t, binding, "ok", map[string]any{
		"op": OpResultSubmit, "id": "Result-prefs", "assignment": "AS-prefs", "candidate": candidate,
	})
}

func (f *closureFixture) passingLeaf(t *testing.T) {
	t.Helper()
	candidate := testvectors.Lifecycle().Subjects["O"].(map[string]any)
	f.child(t)
	f.criterion(t, "O-prefs", closureLeaf)
	f.submit(t, closureLeaf, candidate)
	f.send(t, f.planner, "ok", map[string]any{"op": OpRunOpen, "id": "V-prefs", "obligation": "O-prefs", "result": "Result-prefs"})
	observer := obsBinding(t, f.env, "observer:test", closureCommitment, "V-prefs", candidate, f.proof)
	f.send(t, observer, "ok", map[string]any{"op": OpObservationRecord, "id": "Obs-prefs", "run": "V-prefs"})
	verifier := f.env.roleBinding("verifier", "verifier:test", closureCommitment, strPtr("V-prefs"))
	f.send(t, verifier, "ok", map[string]any{
		"op": OpEvidenceRecord, "id": "E-prefs", "run": "V-prefs", "observation": "Obs-prefs", "verdict": "pass",
	})
}

func TestAC4_IneligibleClosureReasonsAndReads(t *testing.T) {
	defer guard(t)
	f := newClosureFixture(t)
	f.child(t)
	base := f.criterion(t, "O-retries", closureLeaf).Revision
	f.criterion(t, "O-prefs", closureLeaf)
	closeLeaf := map[string]any{"op": OpWorkClose, "id": closureLeaf}

	got := f.send(t, f.closer, "closure_blocked", closeLeaf)
	want := map[string]any{
		"work": closureLeaf,
		"reasons": []any{
			map[string]any{"code": "missing_evidence", "refs": []any{"O-prefs", "O-retries"}},
			map[string]any{"code": "missing_result", "refs": []any{closureLeaf}},
		},
	}
	if !reflect.DeepEqual(got.Details, want) {
		t.Errorf("blocked details = %#v, want %#v", got.Details, want)
	}

	stale, err := f.env.admitOp(t, f.closer, closureCommitment, "p-stale-close", base, closeLeaf)
	if err != nil || stale.Disposition != "rejected" || stale.Code != "stale_base" {
		t.Fatalf("close from before the new criterion = (%+v, %v), want stale_base", stale, err)
	}
	if conflicts, ok := stale.Details["conflicts"].([]any); !ok || !containsClosureConflict(conflicts, "O-prefs") {
		t.Errorf("stale closure conflicts = %v, want new criterion O-prefs", stale.Details)
	}

	for _, tc := range []struct {
		name, code string
		binding    gate.Binding
		op         map[string]any
	}{
		{"wrong_role", "forbidden", f.owner, closeLeaf},
		{"unknown_work", "not_found", f.closer, map[string]any{"op": OpWorkClose, "id": "W2"}},
		{"extra_field", "invalid_op", f.closer, map[string]any{"op": OpWorkClose, "id": closureLeaf, "outcome": nil}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			f.send(t, tc.binding, tc.code, tc.op)
		})
	}
}

func containsClosureConflict(conflicts []any, id string) bool {
	for _, raw := range conflicts {
		if conflict, ok := raw.(map[string]any); ok && conflict["key"] == id {
			return true
		}
	}
	return false
}

func TestAC5_RootAcceptanceBindsTheCurrentOutcome(t *testing.T) {
	defer guard(t)
	f := newClosureFixture(t)
	f.passingLeaf(t)

	closeLeaf := map[string]any{"op": OpWorkClose, "id": closureLeaf}
	reportPath := closureArtifactPath(f, f.proof.ReportSHA256)
	if err := os.Remove(reportPath); err != nil {
		t.Fatal(err)
	}
	f.artifactAbort(t, f.closer, "unavailable", closeLeaf)
	f.restoreReport(t)

	leafClosed := f.send(t, f.closer, "ok", closeLeaf)
	wantLeaf := frozenClosureEvents(closureLeaf, "WorkClosed")
	f.checkClosureEvents(t, leafClosed.Revision, wantLeaf)
	f.send(t, f.closer, "already_decided", closeLeaf)

	f.send(t, f.planner, "ok", map[string]any{"op": OpWorkCoverage, "id": closureRoot, "kind": "any", "k": nil})
	p := f.env.snapshot(t).Projection
	old, err := view.New(p).Outcome(closureRoot)
	if err != nil || old == "" {
		t.Fatalf("read old root outcome: %q, %v", old, err)
	}
	f.send(t, f.planner, "ok", map[string]any{"op": OpWorkCoverage, "id": closureRoot, "kind": "all", "k": nil})

	wantRoot := frozenClosureEvents(closureRoot, "WorkAccepted", "WorkClosed")
	wantRoot = append(wantRoot, frozenClosureEvents(closureCommitment, "CommitmentSatisfied")...)
	current := wantRoot[0].Data["outcome"].(string)
	if old == current {
		t.Fatalf("coverage change left the root outcome unchanged at %s", old)
	}
	f.send(t, f.owner, "outcome_mismatch", map[string]any{"op": OpWorkAccept, "id": closureRoot, "outcome": old})
	accept := map[string]any{"op": OpWorkAccept, "id": closureRoot, "outcome": current}
	blocked := f.send(t, f.closer, "closure_blocked", map[string]any{"op": OpWorkClose, "id": closureRoot})
	wantBlocked := map[string]any{"work": closureRoot,
		"reasons": []any{map[string]any{"code": "awaiting_acceptance", "refs": []any{closureRoot}}}}
	if !reflect.DeepEqual(blocked.Details, wantBlocked) {
		t.Errorf("root closure details = %#v, want %#v", blocked.Details, wantBlocked)
	}
	f.send(t, f.closer, "forbidden", accept)
	f.send(t, f.owner, "forbidden", map[string]any{"op": OpWorkAccept, "id": closureLeaf, "outcome": wantLeaf[0].Data["outcome"]})
	f.send(t, f.owner, "invalid_op", map[string]any{"op": OpWorkAccept, "id": closureRoot, "outcome": current + "\n"})

	if err := os.WriteFile(reportPath, []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.artifactAbort(t, f.owner, "integrity_error", accept)
	if err := os.Remove(reportPath); err != nil {
		t.Fatal(err)
	}
	f.artifactAbort(t, f.owner, "unavailable", accept)
	f.restoreReport(t)

	accepted := f.send(t, f.owner, "ok", accept)
	f.checkClosureEvents(t, accepted.Revision, wantRoot)
	replayed, err := f.env.store.Replay(nil)
	if err != nil {
		t.Fatal(err)
	}
	root, _ := replayed.Projection.Record(closureRoot)
	commitment, _ := replayed.Projection.Record(closureCommitment)
	if root.Fields["state"] != "closed" || root.Fields["closed_outcome"] != current ||
		root.Fields["accepted_outcome"] != current || commitment.Fields["state"] != "satisfied" {
		t.Fatalf("replayed root and commitment fields = %v and %v", root.Fields, commitment.Fields)
	}
	f.send(t, f.owner, "already_decided", accept)
}

func TestAC5_MissingArtifactCandidateAbortsAcceptance(t *testing.T) {
	defer guard(t)
	f := newClosureFixture(t)
	raw := []byte("candidate bytes for the closure artifact test")
	digest, err := f.env.artifacts.Put(raw)
	if err != nil {
		t.Fatal(err)
	}
	f.criterion(t, "O-prefs", closureRoot)
	f.submit(t, closureRoot, map[string]any{"kind": "artifact.bytes", "algorithm": "sha256", "digest": digest})
	f.send(t, f.owner, "ok", map[string]any{"op": OpObligationWaive,
		"id": "X-waive", "obligation": "O-prefs", "version": int64(1),
		"result": "Result-prefs", "reason": "Owner inspected the candidate."})
	outcome, err := view.New(f.env.snapshot(t).Projection).Outcome(closureRoot)
	if err != nil || outcome == "" {
		t.Fatalf("read root outcome: %q, %v", outcome, err)
	}
	if err := os.Remove(closureArtifactPath(f, digest)); err != nil {
		t.Fatal(err)
	}
	accept := map[string]any{"op": OpWorkAccept, "id": closureRoot, "outcome": outcome}
	f.artifactAbort(t, f.owner, "unavailable", accept)
	if _, err := f.env.artifacts.Put(raw); err != nil {
		t.Fatal(err)
	}
	f.send(t, f.owner, "ok", accept)
}

func closureArtifactPath(f *closureFixture, digest string) string {
	return filepath.Join(f.env.artDir, digest[:2], digest)
}

func (f *closureFixture) restoreReport(t *testing.T) {
	t.Helper()
	got, err := f.env.artifacts.Put([]byte(f.proof.ReportUTF8))
	if err != nil || got != f.proof.ReportSHA256 {
		t.Fatalf("restore observation report: got %q, %v, want %q", got, err, f.proof.ReportSHA256)
	}
}

func (f *closureFixture) artifactAbort(t *testing.T, binding gate.Binding, code string, op map[string]any) {
	t.Helper()
	before := f.env.snapshot(t)
	f.next++
	id := fmt.Sprintf("p-closure-%d", f.next)
	receipt, err := f.env.admitOp(t, binding, closureCommitment, id, before.Revision, op)
	if err == nil {
		t.Fatalf("%v returned receipt (%s, %s), want error %s", op, receipt.Disposition, receipt.Code, code)
	}
	requireErrorCode(t, err, code)
	after := f.env.snapshot(t)
	if _, ok := after.Projection.Receipt(binding.ActorID, id); ok || after.Revision != before.Revision ||
		after.HeadHash != before.HeadHash {
		t.Fatalf("artifact failure changed the revision, head hash or receipt set")
	}
}

func frozenClosureEvents(id string, eventTypes ...string) []testvectors.GoldenEvent {
	golden := testvectors.Golden("test_work.test_frozen_leaf_outcome_and_persistent_human_root")
	var events []testvectors.GoldenEvent
	for _, event := range golden.Events {
		for _, kind := range eventTypes {
			if event.Type == kind && event.Data["id"] == id {
				events = append(events, event)
			}
		}
	}
	return events
}

func (f *closureFixture) checkClosureEvents(t *testing.T, revision int64, want []testvectors.GoldenEvent) {
	t.Helper()
	if len(want) == 0 {
		t.Fatal("no frozen closure events selected")
	}
	got, err := f.env.store.Events(revision-int64(len(want)), revision)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want)+1 || got[len(got)-1].Type != "ProposalReceipted" {
		t.Fatalf("event batch = %+v, want %d domain events then a receipt", got, len(want))
	}
	for i, event := range got[:len(want)] {
		if event.Type != want[i].Type || event.EventVersion != want[i].EventVersion || !reflect.DeepEqual(event.Data, want[i].Data) {
			t.Errorf("event %d = %s/%d %v, want %s/%d %v", i, event.Type, event.EventVersion,
				event.Data, want[i].Type, want[i].EventVersion, want[i].Data)
		}
		if event.BatchStart != got[0].Revision || event.BatchSize != int64(len(got)) {
			t.Errorf("event %d has batch [%d, %d], want [%d, %d]", i,
				event.BatchStart, event.BatchSize, got[0].Revision, len(got))
		}
	}
}
