package decision_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/artifacts"
	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/ops/decision"
	"github.com/lookmanrays/purser/internal/kernel/ops/work"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/store"
	"github.com/lookmanrays/purser/internal/kernel/view"
)

func guard(t *testing.T) {
	if value := recover(); value != nil {
		t.Fatalf("panic: %v", value)
	}
}

func TestAC1_DocumentedPremiseEventAndArtifact(t *testing.T) {
	defer guard(t)
	runTrace(t, "example")
}

func TestAC2_TriggerInvalidatesAtObservationRevision(t *testing.T) {
	defer guard(t)
	runTrace(t, "invalidation")
}

func TestAC2_ContinuityOverlay(t *testing.T) {
	defer guard(t)
	runTrace(t, "overlay")
}

func TestAC3_ReplacementRedirectsAndPreservesHistory(t *testing.T) {
	defer guard(t)
	runTrace(t, "supersession")
}

func TestAC4_ConfirmationAndNonTriggerKeepDecisionEffective(t *testing.T) {
	defer guard(t)
	runTrace(t, "non_trigger")
}

func TestAC5_DependencyCycleExplainsUnmetPrerequisites(t *testing.T) {
	defer guard(t)
	runTrace(t, "cycle")
}

func TestAC6_CollectionConflictsUseLastMatchingEvent(t *testing.T) {
	defer guard(t)
	runTrace(t, "collections")
}

func TestAC8_ChangingSupportReopensWorkInTheBatch(t *testing.T) {
	defer guard(t)
	runTrace(t, "closed_support")
}

func TestAC8_AffectedExecutorCannotObservePremise(t *testing.T) {
	defer guard(t)
	runTrace(t, "affected_executor")
}

func TestAC8_ReferenceAdmissionAndProofRejections(t *testing.T) {
	defer guard(t)
	runTrace(t, "rejection_parity")
}

func fixture(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "traces.json"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := codec.DecodeObject(raw)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

type environment struct {
	gate  *gate.Gate
	store *store.Store
	art   *artifacts.Store
	at    time.Time
}

func openEnvironment(t *testing.T) *environment {
	t.Helper()
	dir := t.TempDir()
	reg := projection.Base()
	s, err := store.Open(filepath.Join(dir, "decision.db"), store.Options{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	art, err := artifacts.Open(filepath.Join(dir, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	env := &environment{store: s, art: art}
	g := gate.New(gate.Options{Store: s, Artifacts: art, Clock: func() time.Time { return env.at }})
	env.gate = g
	for _, register := range []func() error{
		func() error { return gate.RegisterM1(g) },
		func() error { return work.Register(g, reg) },
		func() error { return decision.Register(g, reg) },
	} {
		if err := register(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Initialize(); err != nil {
		t.Fatal(err)
	}
	return env
}

func binding(t *testing.T, data map[string]any) gate.Binding {
	t.Helper()
	b := gate.Binding{
		ActorID:     data["actor_id"].(string),
		Role:        data["role"].(string),
		PrincipalID: data["principal_id"].(string),
	}
	if scope, ok := data["commitment"].(string); ok {
		b.Commitment = &scope
	}
	if assignment, ok := data["assignment"].(string); ok {
		b.Assignment = &assignment
	}
	if proof, ok := data["witness"].(map[string]any); ok {
		b.Witness = &gate.Witness{
			Candidate:   proof["candidate"].(map[string]any),
			Definition:  []byte(proof["definition"].(string)),
			Environment: []byte(proof["environment"].(string)),
			Artifact:    []byte(proof["artifact"].(string)),
		}
	}
	if proof, ok := data["premise"].(map[string]any); ok {
		var artifact []byte
		switch value := proof["artifact"].(type) {
		case string:
			artifact = []byte(value)
		case map[string]any:
			artifact = []byte(strings.Repeat(value["repeat"].(string), int(value["size"].(int64))))
		default:
			t.Fatalf("unexpected premise artifact %T", value)
		}

		// The tests branch cannot add a field to the existing Binding declaration.
		// Check and populate the exact public contract field at runtime until it lands.
		field := reflect.ValueOf(&b).Elem().FieldByName("Premise")
		value := reflect.ValueOf(&gate.Premise{Artifact: artifact})
		if !field.IsValid() || !field.CanSet() || field.Type() != value.Type() {
			t.Fatal("gate.Binding.Premise must be a public *gate.Premise field")
		}
		field.Set(value)
	}
	return b
}

func runTrace(t *testing.T, name string) {
	t.Helper()
	steps, ok := fixture(t)[name].([]any)
	if !ok || len(steps) == 0 {
		t.Fatalf("missing trace %q", name)
	}
	env := openEnvironment(t)
	var history *store.Snapshot
	for i, raw := range steps {
		step := raw.(map[string]any)
		ok := t.Run(fmt.Sprintf("%02d %s", i+1, step["label"]), func(t *testing.T) {
			defer guard(t)
			after := runStep(t, env, step)
			if step["history"] == true {
				history = &after
			}
		})
		if !ok {
			t.FailNow()
		}
	}

	head, err := env.store.Snapshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := env.store.Replay(nil)
	if err != nil || !reflect.DeepEqual(replayed, head) {
		t.Fatalf("replay did not reproduce head revision %d: %v", head.Revision, err)
	}
	if history != nil {
		historical, err := env.store.Snapshot(&history.Revision)
		if err != nil || !reflect.DeepEqual(historical, *history) {
			t.Fatalf("historical snapshot at revision %d changed after replacement: %v", history.Revision, err)
		}
	}
}

func runStep(t *testing.T, env *environment, step map[string]any) store.Snapshot {
	t.Helper()
	before, err := env.store.Snapshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	env.at, err = codec.ParseTime(step["at"].(string))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := codec.Encode(step["proposal"])
	if err != nil {
		t.Fatal(err)
	}
	got, err := env.gate.Admit(binding(t, step["binding"].(map[string]any)), raw)
	if code, ok := step["error"].(string); ok {
		var coded *codec.Error
		if !errors.As(err, &coded) || coded.Code != code {
			t.Fatalf("Admit error = %v, want %s", err, code)
		}
		if !reflect.DeepEqual(got, projection.Receipt{}) {
			t.Fatalf("authentication error returned a receipt: %+v", got)
		}
	} else {
		if err != nil {
			t.Fatal(err)
		}
		assertEqual(t, "receipt", map[string]any{
			"actor_id": got.ActorID, "proposal_id": got.ProposalID, "digest": got.Digest,
			"disposition": got.Disposition, "code": got.Code, "details": got.Details, "revision": got.Revision,
		}, step["receipt"])
	}

	after, err := env.store.Snapshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	events := step["events"].([]any)
	if count := after.Revision - before.Revision; count != int64(len(events)) {
		t.Fatalf("committed %d events, want %d", count, len(events))
	}
	if len(events) > 0 {
		checkBatch(t, env.store, before.Revision+1, after.Revision, events)
	}
	if check, ok := step["checkpoint"].(map[string]any); ok {
		checkProjection(t, after.Projection, env.at, check)
	}
	if proof, ok := step["artifact"].(map[string]any); ok {
		digest := proof["digest"].(string)
		want := proof["bytes"].(string)
		artifact, err := env.art.Get(digest)
		if err != nil || string(artifact) != want {
			t.Fatalf("artifact %s = %q, %v, want %q", digest, artifact, err, want)
		}
	}
	return after
}

func checkBatch(t *testing.T, s *store.Store, first, last int64, want []any) {
	t.Helper()
	got, err := s.Events(first, last)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("read %d events, want %d", len(got), len(want))
	}
	for i, event := range got {
		if event.Revision != first+int64(i) || event.BatchStart != first || event.BatchSize != int64(len(want)) {
			t.Fatalf("event %d (%s) does not belong to batch %d..%d", event.Revision, event.Type, first, last)
		}
		assertEqual(t, fmt.Sprintf("event %d", event.Revision),
			map[string]any{"type": event.Type, "event_version": event.EventVersion, "data": event.Data}, want[i])
	}
}

func checkProjection(t *testing.T, p projection.Projection, at time.Time, check map[string]any) {
	t.Helper()
	checksum, err := p.Checksum()
	if err != nil || checksum != check["projection_checksum"] {
		t.Errorf("projection checksum = %q, %v, want %q", checksum, err, check["projection_checksum"])
	}
	v := view.New(p)
	for id, expected := range check["why"].(map[string]any) {
		reasons := v.Reasons(id, at)
		got := make([]any, 0, len(reasons))
		for _, reason := range reasons {
			refs := make([]any, 0, len(reason.Refs))
			for _, ref := range reason.Refs {
				refs = append(refs, ref)
			}
			got = append(got, map[string]any{"code": reason.Code, "refs": refs})
		}
		assertEqual(t, "why "+id, got, expected)
	}
	if answers := check["answers"].(map[string]any); len(answers) > 0 {
		actual := v.Answers(at)
		for key, expected := range answers {
			// Answers uses typed string slices; normalize to the codec's JSON values.
			encoded, err := json.Marshal(actual[key])
			if err != nil {
				t.Fatal(err)
			}
			got, err := codec.Decode(encoded)
			if err != nil {
				t.Fatal(err)
			}
			assertEqual(t, key, got, expected)
		}
	}
	for key, expected := range check["closed"].(map[string]any) {
		if actual := v.Closed(key); actual != expected {
			t.Errorf("Closed(%q) = %t, want %t", key, actual, expected)
		}
	}
}

func assertEqual(t *testing.T, label string, got, want any) {
	t.Helper()
	gotBytes, gotErr := codec.Encode(got)
	wantBytes, wantErr := codec.Encode(want)
	if gotErr != nil || wantErr != nil {
		t.Fatalf("%s cannot be encoded: got %v, want %v", label, gotErr, wantErr)
	}
	if !bytes.Equal(gotBytes, wantBytes) {
		t.Fatalf("%s mismatch\n got %s\nwant %s", label, gotBytes, wantBytes)
	}
}
