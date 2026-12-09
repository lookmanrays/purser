package gate_test

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/artifacts"
	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/ops/work"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/store"
	"github.com/lookmanrays/purser/internal/kernel/view"
	"github.com/lookmanrays/purser/internal/testvectors"
)

// The work probes use tests.test_work.WorkTests from the Python reference with
// the wire-v1 activation, lifecycle-v1 candidate O, and the proof below.
const (
	startDefinition  = "Independent notification scheduling check v1\n"
	startEnvironment = "Python 3.11; local test fixture; no remote actions\n"
	startReport      = "observed"
	startObserver    = "observer:test"
	startVerifier    = "verifier:test"
	startExecutor    = "executor:test"
	startCriterion   = "O-prefs"
	startAssignment  = "AS-prefs"
	startResult      = "Result-prefs"
	startRun         = "V-prefs"
	startObservation = "Obs-prefs"
	startVerdict     = "E-prefs"
	startWaiver      = "X-waive"
	startNewRun      = "V-new"

	startPointer = "Read-pointer"
	startOldKey  = "Read-old"
	startNewKey  = "Read-new"
)

type startFixture struct {
	gate        *gate.Gate
	journal     *store.Store
	artifacts   *artifacts.Store
	artifactDir string
	owner       gate.Binding
	commitment  string
	root        string
	next        int
}

func newStartFixture(t *testing.T, registerReducers func(*projection.Registry) error) *startFixture {
	t.Helper()
	wire := testvectors.Wire()
	reg := projection.Base()
	if registerReducers != nil {
		if err := registerReducers(reg); err != nil {
			t.Fatalf("register fixture reducers: %v", err)
		}
	}
	dir := t.TempDir()
	artDir := filepath.Join(dir, "artifacts")
	art, err := artifacts.Open(artDir)
	if err != nil {
		t.Fatalf("open artifact store: %v", err)
	}
	s, err := store.Open(filepath.Join(dir, "journal.db"), store.Options{Registry: reg})
	if err != nil {
		t.Fatalf("open journal: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close journal: %v", err)
		}
	})
	var at time.Time
	g := gate.New(gate.Options{Store: s, Artifacts: art, Clock: func() time.Time { return at }})
	if err := gate.RegisterM1(g); err != nil {
		t.Fatalf("register M1: %v", err)
	}
	if err := work.Register(g, reg); err != nil {
		t.Fatalf("register work: %v", err)
	}
	if _, err := s.Initialize(); err != nil {
		t.Fatalf("initialize journal: %v", err)
	}
	f := &startFixture{
		gate: g, journal: s, artifacts: art, artifactDir: artDir,
		owner: gate.Binding{
			ActorID:     wire.Binding["actor_id"].(string),
			Role:        wire.Binding["role"].(string),
			PrincipalID: wire.Binding["principal_id"].(string),
		},
		commitment: wire.Proposals[0]["commitment"].(string),
		root:       wire.Proposals[0]["ops"].([]any)[0].(map[string]any)["root"].(string),
	}
	for i, proposal := range wire.Proposals {
		at, err = codec.ParseTime(wire.ClockByBatch[i])
		if err != nil {
			t.Fatalf("parse wire clock %d: %v", i, err)
		}
		want := wire.Expected.AdmissionReplies[i]["stdout"].(map[string]any)["receipt"].(map[string]any)
		got := f.admit(t, f.owner, startEncode(t, proposal))
		if got.Code != want["code"] || got.Disposition != want["disposition"] || got.Revision != want["revision"] {
			t.Fatalf("wire proposal %d = %+v, want %v", i, got, want)
		}
	}
	return f
}

func startEncode(t *testing.T, proposal map[string]any) []byte {
	t.Helper()
	raw, err := codec.Encode(proposal)
	if err != nil {
		t.Fatalf("encode proposal: %v", err)
	}
	return raw
}

func (f *startFixture) snapshot(t *testing.T) store.Snapshot {
	t.Helper()
	head, err := f.journal.Snapshot(nil)
	if err != nil {
		t.Fatalf("read head: %v", err)
	}
	return head
}

func (f *startFixture) binding(role, actor, assignment string) gate.Binding {
	b := gate.Binding{Role: role, ActorID: actor, PrincipalID: f.owner.PrincipalID, Commitment: &f.commitment}
	if assignment != "" {
		b.Assignment = &assignment
	}
	return b
}

func (f *startFixture) proposal(t *testing.T, base int64, ops ...any) []byte {
	t.Helper()
	f.next++
	return startEncode(t, map[string]any{
		"v": int64(1), "proposal_id": fmt.Sprintf("p-%d", f.next), "commitment": f.commitment,
		"base_revision": base, "ops": ops, "justification": []any{},
	})
}

func (f *startFixture) admit(t *testing.T, b gate.Binding, raw []byte) projection.Receipt {
	t.Helper()
	r, err := f.gate.Admit(b, raw)
	if err != nil {
		t.Fatalf("admit %s: %v", raw, err)
	}
	return r
}

func (f *startFixture) send(t *testing.T, b gate.Binding, op map[string]any) projection.Receipt {
	t.Helper()
	r := f.admit(t, b, f.proposal(t, f.snapshot(t).Revision, op))
	if r.Disposition != "admitted" || r.Code != "ok" {
		t.Fatalf("setup %v = %+v, want admitted/ok", op, r)
	}
	return r
}

func (f *startFixture) retry(t *testing.T, b gate.Binding, raw []byte, want projection.Receipt) {
	t.Helper()
	before := f.snapshot(t)
	if got := f.admit(t, b, raw); !reflect.DeepEqual(got, want) {
		t.Errorf("retry receipt = %+v, want %+v", got, want)
	}
	after := f.snapshot(t)
	if after.Revision != before.Revision || after.HeadHash != before.HeadHash {
		t.Errorf("retry changed head from %d/%s to %d/%s", before.Revision, before.HeadHash, after.Revision, after.HeadHash)
	}
}

func (f *startFixture) events(t *testing.T, before int64, r projection.Receipt, want ...string) {
	t.Helper()
	after := f.snapshot(t)
	if r.Revision != before+int64(len(want)) || after.Revision != r.Revision {
		t.Errorf("receipt revision %d, head %d, want %d after %v", r.Revision, after.Revision, before+int64(len(want)), want)
	}
	events, err := f.journal.Events(before+1, after.Revision)
	if err != nil {
		t.Errorf("read appended events: %v", err)
		return
	}
	var got []string
	for _, event := range events {
		got = append(got, event.Type)
	}
	if !slices.Equal(got, want) {
		t.Errorf("appended events = %v, want %v", got, want)
	}
}

func startConflict(key string, rev int64) map[string]any {
	return map[string]any{"conflicts": []any{map[string]any{"key": key, "changed": rev}}}
}

type startOperator struct {
	name  string
	apply func(gate.Tentative, map[string]any, *gate.ReadSet) gate.Outcome
}

func (op startOperator) Name() string { return op.name }

func (op startOperator) Apply(state gate.Tentative, fields map[string]any, reads *gate.ReadSet) (gate.Outcome, error) {
	return op.apply(state, fields, reads), nil
}

func (f *startFixture) register(t *testing.T, op startOperator) map[string]any {
	t.Helper()
	if err := f.gate.Register(op); err != nil {
		t.Fatalf("register %s: %v", op.name, err)
	}
	return map[string]any{"op": op.name}
}

const startSetEvent = "StartReadFixtureSet"

func registerStartReducer(reg *projection.Registry) error {
	return reg.Register(startSetEvent, 1, func(p projection.Projection, data map[string]any, rev, _ int64) (projection.Projection, projection.Changes, error) {
		id := data["id"].(string)
		record := projection.Record{
			ID: id, Commitment: data["commitment"].(string), Kind: "StartReadFixture", Changed: rev,
			Fields: map[string]any{"target": data["target"]},
		}
		p.Records = slices.Clone(p.Records)
		i, exists := slices.BinarySearchFunc(p.Records, id, func(r projection.Record, key string) int {
			return strings.Compare(r.ID, key)
		})
		if exists {
			p.Records[i] = record
		} else {
			p.Records = slices.Insert(p.Records, i, record)
		}
		return p, projection.Changes{Records: []string{id}}, nil
	})
}

func startSet(id, target string) map[string]any {
	return map[string]any{"op": "test.start-set", "id": id, "target": target}
}

func newStartReadFixture(t *testing.T) *startFixture {
	t.Helper()
	f := newStartFixture(t, registerStartReducer)
	f.register(t, startOperator{name: "test.start-set", apply: func(state gate.Tentative, fields map[string]any, reads *gate.ReadSet) gate.Outcome {
		id := fields["id"].(string)
		reads.Record(id)
		return gate.Outcome{Events: []codec.EventSpec{{
			Type: startSetEvent, EventVersion: 1, Data: map[string]any{
				"id": id, "commitment": state.Commitment, "target": fields["target"],
			},
		}}}
	}})
	f.send(t, f.owner, startSet(startOldKey, "initial"))
	f.send(t, f.owner, startSet(startNewKey, "initial"))
	f.send(t, f.owner, startSet(startPointer, startOldKey))
	return f
}

func TestAC1_DynamicReadsUseCommittedStart(t *testing.T) {
	defer guardReadOrder(t)

	for _, tt := range []struct {
		name      string
		update    string
		conflicts bool
	}{
		{name: "committed_target_changed", update: startOldKey, conflicts: true},
		{name: "tentative_target_changed", update: startNewKey},
	} {
		t.Run(tt.name, func(t *testing.T) {
			defer guardReadOrder(t)
			f := newStartReadFixture(t)
			reader := f.register(t, startOperator{name: "test.start-follow", apply: func(state gate.Tentative, _ map[string]any, reads *gate.ReadSet) gate.Outcome {
				reads.Record(startPointer)
				if pointer, ok := state.Projection.Record(startPointer); ok {
					reads.Record(pointer.Fields["target"].(string))
				}
				return gate.Outcome{}
			}})
			base := f.snapshot(t).Revision
			before := f.send(t, f.owner, startSet(tt.update, "changed")).Revision
			read := f.admit(t, f.owner, f.proposal(t, base, startSet(startPointer, startNewKey), reader))
			if tt.conflicts {
				wantReadOrderRejection(t, read, "stale_base", startConflict(tt.update, before-1))
				f.events(t, before, read, "ProposalReceipted")
			} else {
				if read.Disposition != "admitted" || read.Code != "ok" || len(read.Details) != 0 {
					t.Errorf("receipt = %+v, want admitted/ok with no conflicts", read)
				}
				f.events(t, before, read, startSetEvent, "ProposalReceipted")
			}
		})
	}
}

func (f *startFixture) criterion() map[string]any {
	return map[string]any{
		"op": work.OpObligationSet, "id": startCriterion, "work": f.root, "version": int64(1),
		"title": "Queue behavior", "observer": startObserver, "verifier": startVerifier,
		"definition_sha256": artifacts.Digest([]byte(startDefinition)), "environment_sha256": artifacts.Digest([]byte(startEnvironment)),
	}
}

func startUnknown() map[string]any { return map[string]any{"op": "test.start-unknown"} }

func TestAC2_ValidationUsesCommittedStartInProposalOrder(t *testing.T) {
	defer guardReadOrder(t)

	t.Run("readless_rejection_precedes_unknown_op", func(t *testing.T) {
		defer guardReadOrder(t)
		f := newStartFixture(t, nil)
		details := map[string]any{"field": "probe-field"}
		reject := f.register(t, startOperator{name: "test.start-reject", apply: func(gate.Tentative, map[string]any, *gate.ReadSet) gate.Outcome {
			return gate.Outcome{Rejection: &gate.Rejection{Code: "invalid_op", Details: details}}
		}})
		before := f.snapshot(t).Revision
		r := f.admit(t, f.owner, f.proposal(t, before, reject, startUnknown()))
		wantReadOrderRejection(t, r, "invalid_op", details)
		f.events(t, before, r, "ProposalReceipted")
	})

	t.Run("duplicate_enrollment_validates_before_unknown_op", func(t *testing.T) {
		defer guardReadOrder(t)
		f := newStartFixture(t, nil)
		const base = 8
		if got := f.snapshot(t).Revision; got != base {
			t.Fatalf("enrollment head = %d, want %d", got, base)
		}
		b := f.binding("verifier", startVerifier, startCriterion)
		b.Criterion = &gate.Criterion{
			Work: f.root, Observer: startObserver, Definition: []byte(startDefinition), Environment: []byte(startEnvironment),
		}
		op := f.criterion()
		raw := f.proposal(t, base, op, op, startUnknown())
		r := f.admit(t, b, raw)
		wantReadOrderRejection(t, r, "unknown_op", map[string]any{})
		f.events(t, base, r, "ProposalReceipted")
		f.retry(t, b, raw, r)
	})

	t.Run("tentative_only_rejection_yields_to_conflict", func(t *testing.T) {
		defer guardReadOrder(t)
		f := newStartReadFixture(t)
		reader := f.register(t, startOperator{name: "test.start-read", apply: func(_ gate.Tentative, _ map[string]any, reads *gate.ReadSet) gate.Outcome {
			reads.Record(startOldKey)
			return gate.Outcome{}
		}})
		details := map[string]any{"field": "target"}
		reject := f.register(t, startOperator{name: "test.start-reject-tentative", apply: func(state gate.Tentative, _ map[string]any, _ *gate.ReadSet) gate.Outcome {
			if pointer, ok := state.Projection.Record(startPointer); ok && pointer.Fields["target"] == startNewKey {
				return gate.Outcome{Rejection: &gate.Rejection{Code: "forbidden", Details: details}}
			}
			return gate.Outcome{}
		}})
		base := f.snapshot(t).Revision
		head := f.send(t, f.owner, startSet(startOldKey, "changed")).Revision
		ops := []any{reader, startSet(startPointer, startNewKey), reject}
		r := f.admit(t, f.owner, f.proposal(t, base, ops...))
		wantReadOrderRejection(t, r, "stale_base", startConflict(startOldKey, head-1))
		f.events(t, head, r, "ProposalReceipted")

		head = f.snapshot(t).Revision
		fresh := f.admit(t, f.owner, f.proposal(t, head, ops...))
		wantReadOrderRejection(t, fresh, "forbidden", details)
		f.events(t, head, fresh, "ProposalReceipted")
	})
}

func startOpenRun(id string) map[string]any {
	return map[string]any{"op": work.OpRunOpen, "id": id, "obligation": startCriterion, "result": startResult}
}

func (f *startFixture) prepareRun(t *testing.T) (beforeOpen int64, observer gate.Binding, observation map[string]any) {
	t.Helper()
	candidate := testvectors.Lifecycle().Subjects["O"].(map[string]any)
	planner := f.binding("planner", "planner:test", "")
	f.send(t, f.owner, f.criterion())
	f.send(t, planner, map[string]any{"op": work.OpWorkAssign, "id": startAssignment, "work": f.root, "executor": startExecutor})
	beforeOpen = f.send(t, f.binding("executor", startExecutor, startAssignment), map[string]any{
		"op": work.OpResultSubmit, "id": startResult, "assignment": startAssignment, "candidate": candidate,
	}).Revision
	f.send(t, planner, startOpenRun(startRun))

	observer = f.binding("observer", startObserver, startRun)
	observer.Witness = &gate.Witness{
		Candidate: candidate, Definition: []byte(startDefinition), Environment: []byte(startEnvironment), Artifact: []byte(startReport),
	}
	observation = map[string]any{"op": work.OpObservationRecord, "id": startObservation, "run": startRun}
	return beforeOpen, observer, observation
}

func (f *startFixture) artifactTree(t *testing.T) map[string]string {
	t.Helper()
	tree := make(map[string]string)
	err := filepath.WalkDir(f.artifactDir, func(path string, d fs.DirEntry, err error) error {
		if path == f.artifactDir && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if path == f.artifactDir {
			return nil
		}
		rel, err := filepath.Rel(f.artifactDir, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			tree[rel+"/"] = ""
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		tree[rel] = string(raw)
		return nil
	})
	if err != nil {
		t.Fatalf("read artifact tree: %v", err)
	}
	return tree
}

func TestAC3_ArtifactPublicationFollowsValidationAndConflicts(t *testing.T) {
	defer guardReadOrder(t)

	// Reference cases from WorkTests. Record a root criterion, assign and
	// submit prefs, then open V-prefs. The run is written at 15, with head 16.
	for _, tt := range []struct {
		name      string
		corrupt   bool
		duplicate bool
		unknown   bool
		stale     bool
	}{
		{name: "corrupt_single_observation", corrupt: true},
		{name: "corrupt_duplicate_observations", corrupt: true, duplicate: true},
		{name: "unknown_suffix_leaves_store_unchanged", unknown: true},
		{name: "stale_run_leaves_store_unchanged", stale: true},
		{name: "admitted_observation_and_retry"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			defer guardReadOrder(t)
			f := newStartFixture(t, nil)
			beforeOpen, b, observation := f.prepareRun(t)
			before := f.snapshot(t)
			base := before.Revision
			ops := []any{observation}
			if tt.duplicate {
				ops = append(ops, observation)
			}
			if tt.unknown {
				ops = append(ops, startUnknown())
			}
			if tt.stale {
				base = beforeOpen
			}
			var corruptPath string
			if tt.corrupt {
				key := artifacts.Digest(b.Witness.Artifact)
				dir := filepath.Join(f.artifactDir, key[:2])
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatalf("create artifact shard: %v", err)
				}
				corruptPath = filepath.Join(dir, key)
				if err := os.WriteFile(corruptPath, []byte("corrupt"), 0o600); err != nil {
					t.Fatalf("seed corrupt witness: %v", err)
				}
			}
			tree := f.artifactTree(t)
			raw := f.proposal(t, base, ops...)
			if tt.corrupt {
				r, err := f.gate.Admit(b, raw)
				var typed *codec.Error
				if !errors.As(err, &typed) || typed.Code != "integrity_error" || !reflect.DeepEqual(r, projection.Receipt{}) {
					t.Errorf("corrupt witness = (%+v, %v), want integrity_error without receipt", r, err)
				}
				after := f.snapshot(t)
				if after.Revision != before.Revision || after.HeadHash != before.HeadHash {
					t.Errorf("corrupt witness changed journal head from %d/%s to %d/%s", before.Revision, before.HeadHash, after.Revision, after.HeadHash)
				}
				if got, err := os.ReadFile(corruptPath); err != nil || string(got) != "corrupt" {
					t.Errorf("preseeded artifact = %q, %v, want corrupt", got, err)
				}
				return
			}

			r := f.admit(t, b, raw)
			switch {
			case tt.unknown:
				wantReadOrderRejection(t, r, "unknown_op", map[string]any{})
			case tt.stale:
				wantReadOrderRejection(t, r, "stale_base", startConflict(startRun, beforeOpen+1))
			default:
				if r.Disposition != "admitted" || r.Code != "ok" || len(r.Details) != 0 {
					t.Fatalf("valid observation = %+v, want admitted/ok", r)
				}
				f.events(t, before.Revision, r, "ObservationRecorded", "ProposalReceipted")
				for _, blob := range [][]byte{b.Witness.Definition, b.Witness.Environment, b.Witness.Artifact} {
					key := artifacts.Digest(blob)
					got, err := f.artifacts.Get(key)
					if err != nil || !bytes.Equal(got, blob) {
						t.Errorf("artifact %s = %q, %v, want %q", key, got, err, blob)
					}
				}
				published := f.artifactTree(t)
				f.retry(t, b, raw, r)
				if got := f.artifactTree(t); !reflect.DeepEqual(got, published) {
					t.Errorf("retry changed artifact tree from %v to %v", published, got)
				}
				return
			}
			f.events(t, before.Revision, r, "ProposalReceipted")
			if got := f.artifactTree(t); !reflect.DeepEqual(got, tree) {
				t.Errorf("rejection changed artifact tree from %v to %v", tree, got)
			}
		})
	}
}

func (f *startFixture) prepareAcceptance(t *testing.T) (base int64, accept map[string]any) {
	t.Helper()
	_, observer, observation := f.prepareRun(t)
	f.send(t, observer, observation)
	base = f.send(t, f.owner, map[string]any{
		"op": work.OpObligationWaive, "id": startWaiver, "obligation": startCriterion, "version": int64(1),
		"result": startResult, "reason": "Owner inspected the candidate.",
	}).Revision
	// WorkTests.view().basis("W-root") after the waiver. The verdict that
	// follows remains a dependency, although the waiver supplies the witness.
	basis := map[string]any{
		"work": f.root, "generation": int64(1), "candidate": testvectors.Lifecycle().Subjects["O"],
		"coverage": nil, "children": []any{}, "witnesses": []any{}, "decisions": []any{}, "effects": []any{},
		"obligations": []any{map[string]any{
			"id": startCriterion, "version": int64(1), "run": nil, "evidence": nil, "waiver": startWaiver,
		}},
	}
	digest, err := codec.Hash(codec.TagOutcome, basis)
	if err != nil {
		t.Fatalf("hash reference waiver basis: %v", err)
	}
	f.send(t, f.binding("verifier", startVerifier, startRun), map[string]any{
		"op": work.OpEvidenceRecord, "id": startVerdict, "run": startRun,
		"observation": startObservation, "verdict": "pass",
	})
	accept = map[string]any{"op": work.OpWorkAccept, "id": f.root, "outcome": digest}
	return base, accept
}

func (f *startFixture) wantClosed(t *testing.T, outcome any) {
	t.Helper()
	after := f.snapshot(t)
	root, _ := after.Projection.Record(f.root)
	commitment, _ := after.Projection.Record(f.commitment)
	if root.Fields["state"] != "closed" || root.Fields["accepted_outcome"] != outcome ||
		commitment.Fields["state"] != "satisfied" || !view.New(after.Projection).Closed(f.root) {
		t.Errorf("root = %v, commitment = %v, want closed and satisfied with accepted outcome %s", root.Fields, commitment.Fields, outcome)
	}
}

func TestAC4_RunReplacementCannotHideStaleVerdict(t *testing.T) {
	defer guardReadOrder(t)

	for _, tt := range []struct {
		name    string
		replace bool
		fresh   bool
	}{
		{name: "standalone_at_stale_base"},
		{name: "replacement_at_stale_base", replace: true},
		{name: "replacement_at_fresh_base", replace: true, fresh: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			defer guardReadOrder(t)
			f := newStartFixture(t, nil)
			base, accept := f.prepareAcceptance(t)
			before := f.snapshot(t)
			ops := []any{accept}
			if tt.replace {
				ops = []any{startOpenRun(startNewRun), accept}
			}
			if tt.fresh {
				r := f.admit(t, f.owner, f.proposal(t, before.Revision, ops...))
				if r.Disposition != "admitted" || r.Code != "ok" || len(r.Details) != 0 {
					t.Errorf("fresh batch = %+v, want admitted/ok", r)
				}
				f.events(t, before.Revision, r, "RunOpened", "WorkAccepted", "WorkClosed", "CommitmentSatisfied", "ProposalReceipted")
				f.wantClosed(t, accept["outcome"])
				return
			}
			r := f.admit(t, f.owner, f.proposal(t, base, ops...))
			wantReadOrderRejection(t, r, "stale_base", startConflict(startVerdict, base+1))
			f.events(t, before.Revision, r, "ProposalReceipted")
			after := f.snapshot(t)
			if !reflect.DeepEqual(before.Projection.Records, after.Projection.Records) ||
				!reflect.DeepEqual(before.Projection.Edges, after.Projection.Edges) {
				t.Error("stale acceptance changed the domain projection")
			}
		})
	}
}

func TestAC5_ExistingAdmissionTestsStillPass(t *testing.T) {
	defer guardReadOrder(t)

	// This P1-04d baseline also exercises the P1-08g, P1-04a and P1-03
	// gate suites, including the amended TestAC10_TentativeUsesStoreRegistry.
	t.Run("EarlierGateBaselines", TestAC4_EarlierGateTestsStillPass)
	t.Run("P104dReadThenReject", TestAC1_ReadThenRejectUsesConflicts)
	t.Run("P104dReadlessReject", TestAC2_ReadlessRejectPreservesCodeAndDetails)
	t.Run("P104dCoverageReadOrder", TestAC3_WorkCoverageReadOrder)
	t.Run("P105RootAcceptance", func(t *testing.T) {
		defer guardReadOrder(t)
		f := newStartFixture(t, nil)
		_, accept := f.prepareAcceptance(t)
		before := f.snapshot(t).Revision
		staleDigest := make(map[string]any, len(accept))
		for key, value := range accept {
			staleDigest[key] = value
		}
		staleDigest["outcome"] = strings.Repeat("0", 64)
		r := f.admit(t, f.owner, f.proposal(t, before, staleDigest))
		wantReadOrderRejection(t, r, "outcome_mismatch", map[string]any{})
		f.events(t, before, r, "ProposalReceipted")

		before = f.snapshot(t).Revision
		r = f.send(t, f.owner, accept)
		f.events(t, before, r, "WorkAccepted", "WorkClosed", "CommitmentSatisfied", "ProposalReceipted")
		f.wantClosed(t, accept["outcome"])
	})
}
