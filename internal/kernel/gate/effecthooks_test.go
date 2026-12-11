package gate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/store"
)

type ehBranchCase struct {
	Name  string `json:"name"`
	Input string `json:"input"`
	Valid bool   `json:"valid"`
}

type ehGitPathsCase struct {
	Name  string   `json:"name"`
	Input []string `json:"input"`
	Valid bool     `json:"valid"`
}

type ehGitPrepJSON struct {
	IntentDigest       string   `json:"intent_digest"`
	RepositoryInstance string   `json:"repository_instance"`
	ChangedPaths       []string `json:"changed_paths"`
}

type ehGitObsJSON struct {
	IntentDigest        string  `json:"intent_digest"`
	RepositoryInstance  string  `json:"repository_instance"`
	Attempt             string  `json:"attempt"`
	State               string  `json:"state"`
	Reason              string  `json:"reason"`
	Repository          string  `json:"repository"`
	Resource            string  `json:"resource"`
	ExpectedOld         string  `json:"expected_old"`
	Target              string  `json:"target"`
	BranchTip           *string `json:"branch_tip"`
	ReceiptRef          string  `json:"receipt_ref"`
	ReceiptTarget       *string `json:"receipt_target"`
	WriterQuiescent     bool    `json:"writer_quiescent"`
	HistoryIntact       bool    `json:"history_intact"`
	MatchingTransitions *int64  `json:"matching_transitions"`
}

type ehBindingJSON struct {
	ActorID        string         `json:"actor_id"`
	Role           string         `json:"role"`
	PrincipalID    string         `json:"principal_id"`
	Commitment     *string        `json:"commitment"`
	Assignment     *string        `json:"assignment"`
	GitPreparation *ehGitPrepJSON `json:"git_preparation"`
	GitObservation *ehGitObsJSON  `json:"git_observation"`
	ExtraKey       any            `json:"extra_key"`
	Launcher       any            `json:"launcher"`
	Extra          any            `json:"extra"`
	HasUnknown     bool           `json:"-"`
}

type ehAuthCase struct {
	Name          string          `json:"name"`
	RawBinding    json.RawMessage `json:"binding"`
	ExpectedError string          `json:"expected_error"`
}

type ehObsCanonicalCase struct {
	Name          string       `json:"name"`
	Object        ehGitObsJSON `json:"object"`
	CanonicalJSON string       `json:"canonical_json"`
	SHA256        string       `json:"sha256"`
}

type ehParity struct {
	Comment                   string               `json:"_comment"`
	BranchCases               []ehBranchCase       `json:"branch_cases"`
	GitPathsCases             []ehGitPathsCase     `json:"git_paths_cases"`
	AuthenticateCases         []ehAuthCase         `json:"authenticate_cases"`
	ObservationCanonicalCases []ehObsCanonicalCase `json:"observation_canonical_cases"`
}

func readEHParity(t *testing.T) *ehParity {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "effecthooks", "parity.json"))
	if err != nil {
		t.Fatalf("read testdata/effecthooks/parity.json: %v", err)
	}
	var p ehParity
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatalf("decode effecthooks/parity.json: %v", err)
	}
	return &p
}

func setGitPreparation(t *testing.T, b *Binding, gp *GitPreparation) {
	t.Helper()
	f := reflect.ValueOf(b).Elem().FieldByName("GitPreparation")
	if !f.IsValid() {
		t.Fatal("Binding missing GitPreparation field")
	}
	want := reflect.TypeOf(gp)
	if f.Type() != want {
		t.Fatalf("Binding.GitPreparation has type %v, want %v", f.Type(), want)
	}
	f.Set(reflect.ValueOf(gp))
}

func setGitObservation(t *testing.T, b *Binding, obs *GitObservation) {
	t.Helper()
	f := reflect.ValueOf(b).Elem().FieldByName("GitObservation")
	if !f.IsValid() {
		t.Fatal("Binding missing GitObservation field")
	}
	want := reflect.TypeOf(obs)
	if f.Type() != want {
		t.Fatalf("Binding.GitObservation has type %v, want %v", f.Type(), want)
	}
	f.Set(reflect.ValueOf(obs))
}

func getTentativeOpCount(t *testing.T, tent Tentative) int {
	t.Helper()
	f := reflect.ValueOf(tent).FieldByName("OpCount")
	if !f.IsValid() {
		t.Fatal("Tentative missing OpCount field")
	}
	if f.Kind() != reflect.Int {
		t.Fatalf("Tentative.OpCount has kind %v, want int", f.Kind())
	}
	return int(f.Int())
}

func setOutcomeHold(t *testing.T, out *Outcome, h *Hold) {
	t.Helper()
	f := reflect.ValueOf(out).Elem().FieldByName("Hold")
	if !f.IsValid() {
		t.Fatal("Outcome missing Hold field")
	}
	want := reflect.TypeOf(h)
	if f.Type() != want {
		t.Fatalf("Outcome.Hold has type %v, want %v", f.Type(), want)
	}
	f.Set(reflect.ValueOf(h))
}

func (p ehGitPrepJSON) toGate() *GitPreparation {
	paths := make([]string, len(p.ChangedPaths))
	copy(paths, p.ChangedPaths)
	return &GitPreparation{
		IntentDigest:       p.IntentDigest,
		RepositoryInstance: p.RepositoryInstance,
		ChangedPaths:       paths,
	}
}

func (o ehGitObsJSON) toGate() *GitObservation {
	return &GitObservation{
		IntentDigest:        o.IntentDigest,
		RepositoryInstance:  o.RepositoryInstance,
		Attempt:             o.Attempt,
		State:               o.State,
		Reason:              o.Reason,
		Repository:          o.Repository,
		Resource:            o.Resource,
		ExpectedOld:         o.ExpectedOld,
		Target:              o.Target,
		BranchTip:           o.BranchTip,
		ReceiptRef:          o.ReceiptRef,
		ReceiptTarget:       o.ReceiptTarget,
		WriterQuiescent:     o.WriterQuiescent,
		HistoryIntact:       o.HistoryIntact,
		MatchingTransitions: o.MatchingTransitions,
	}
}

func decodeAuthBinding(t *testing.T, raw json.RawMessage) Binding {
	t.Helper()
	var bj ehBindingJSON
	if err := json.Unmarshal(raw, &bj); err != nil {
		t.Fatalf("unmarshal binding JSON: %v", err)
	}
	var rawMap map[string]any
	if err := json.Unmarshal(raw, &rawMap); err != nil {
		t.Fatalf("unmarshal binding map: %v", err)
	}
	b := Binding{
		ActorID:     bj.ActorID,
		Role:        bj.Role,
		PrincipalID: bj.PrincipalID,
		Commitment:  bj.Commitment,
		Assignment:  bj.Assignment,
	}
	if bj.GitPreparation != nil {
		setGitPreparation(t, &b, bj.GitPreparation.toGate())
	}
	if bj.GitObservation != nil {
		setGitObservation(t, &b, bj.GitObservation.toGate())
	}
	known := map[string]bool{
		"actor_id": true, "role": true, "principal_id": true,
		"commitment": true, "assignment": true,
		"git_preparation": true, "git_observation": true,
	}
	for k, v := range rawMap {
		if !known[k] {
			if b.Attachments == nil {
				b.Attachments = make(map[string]any)
			}
			b.Attachments[k] = v
		}
	}
	return b
}

type ehHookEnv struct {
	store     *store.Store
	gate      *Gate
	artifacts *fakeArtifactStore
	clock     time.Time
	rev       int64
}

func newEHEnv(t *testing.T, reg *projection.Registry, clockAt string) *ehHookEnv {
	t.Helper()
	if reg == nil {
		reg = projection.Base()
	}
	s, w := openFixtureStore(t, reg)
	ts, err := codec.ParseTime(clockAt)
	if err != nil {
		t.Fatalf("ParseTime(%q): %v", clockAt, err)
	}
	env := &ehHookEnv{
		store:     s,
		artifacts: newFakeArtifactStore(),
		clock:     ts,
	}
	env.gate = New(Options{
		Store:     s,
		Artifacts: env.artifacts,
		Clock:     func() time.Time { return env.clock },
	})
	if err := RegisterM1(env.gate); err != nil {
		t.Fatalf("RegisterM1: %v", err)
	}
	b := bindingFromWire(w)
	r, err := env.gate.Admit(b, encodeProposal(t, map[string]any{
		"v":             int64(1),
		"proposal_id":   "p-init-eh",
		"commitment":    "C-hook",
		"base_revision": int64(0),
		"ops": []any{map[string]any{
			"op":        "commitment.create",
			"id":        "C-hook",
			"root":      "W-hook",
			"statement": "Effect gate hook test commitment.",
		}},
		"justification": []any{},
	}))
	if err != nil || r.Disposition != "admitted" {
		t.Fatalf("init commitment = (%+v, %v)", r, err)
	}
	env.rev = r.Revision
	return env
}

type ehStubOp struct {
	name        string
	applyFn     func(t Tentative, op map[string]any, reads *ReadSet) (Outcome, error)
	priorAccess func(at store.Snapshot, op map[string]any, b Binding) bool
}

func (o *ehStubOp) Name() string { return o.name }

func (o *ehStubOp) Apply(t Tentative, op map[string]any, reads *ReadSet) (Outcome, error) {
	if o.applyFn != nil {
		return o.applyFn(t, op, reads)
	}
	return Outcome{}, nil
}

func (o *ehStubOp) PriorAccess(at store.Snapshot, op map[string]any, b Binding) bool {
	if o.priorAccess != nil {
		return o.priorAccess(at, op, b)
	}
	return true
}

type ehApproverOp struct {
	name      string
	applyFn   func(t Tentative, op map[string]any, reads *ReadSet) (Outcome, error)
	approveFn func(t Tentative, request map[string]any) (Outcome, error)
}

func (o *ehApproverOp) Name() string { return o.name }

func (o *ehApproverOp) Apply(t Tentative, op map[string]any, reads *ReadSet) (Outcome, error) {
	if o.applyFn != nil {
		return o.applyFn(t, op, reads)
	}
	return Outcome{}, nil
}

func (o *ehApproverOp) Approve(t Tentative, request map[string]any) (Outcome, error) {
	if o.approveFn != nil {
		return o.approveFn(t, request)
	}
	return Outcome{}, nil
}

func strPtr(s string) *string { return &s }

// AC-1: Each Git proof on a wrong role, and each proof_valid violation, gives unauthenticated
// with nothing stored; a valid proof on its role passes authentication.
func TestAC1_GitProofsAndRoles(t *testing.T) {
	defer guard(t)

	p := readEHParity(t)

	t.Run("AuthenticateParity", func(t *testing.T) {
		defer guard(t)
		for _, tc := range p.AuthenticateCases {
			t.Run(tc.Name, func(t *testing.T) {
				defer guard(t)
				env := newEHEnv(t, nil, "2026-11-18T12:00:00.000000Z")
				called := false
				if err := env.gate.Register(&ehStubOp{
					name: "test.hook",
					applyFn: func(tent Tentative, _ map[string]any, _ *ReadSet) (Outcome, error) {
						called = true
						if tent.Artifacts != nil {
							if _, err := tent.Artifacts.Put([]byte("staged")); err != nil {
								return Outcome{}, err
							}
						}
						return Outcome{}, nil
					},
				}); err != nil {
					t.Fatalf("Register: %v", err)
				}

				b := decodeAuthBinding(t, tc.RawBinding)
				raw := encodeProposal(t, map[string]any{
					"v":             int64(1),
					"proposal_id":   "p-auth-" + tc.Name,
					"commitment":    "C-hook",
					"base_revision": env.rev,
					"ops":           []any{map[string]any{"op": "test.hook"}},
					"justification": []any{},
				})

				r, err := env.gate.Admit(b, raw)
				if tc.ExpectedError != "" {
					requireErrorCode(t, err, tc.ExpectedError)
					if called {
						t.Errorf("%s: Apply was called despite %s", tc.Name, tc.ExpectedError)
					}
					snap, snapErr := env.store.Snapshot(nil)
					if snapErr != nil {
						t.Fatalf("Snapshot: %v", snapErr)
					}
					if snap.Revision != env.rev {
						t.Errorf("%s: head revision changed from %d to %d", tc.Name, env.rev, snap.Revision)
					}
					if len(env.artifacts.data) != 0 {
						t.Errorf("%s: artifact store has %d entries, want 0", tc.Name, len(env.artifacts.data))
					}
					return
				}
				if err != nil {
					t.Fatalf("%s: unexpected error %v", tc.Name, err)
				}
				if r.Disposition != "admitted" || !called {
					t.Errorf("%s: got (%+v, called=%v), want admitted with Apply called", tc.Name, r, called)
				}
			})
		}
	})

	t.Run("MixedProofCombinationsRejected", func(t *testing.T) {
		defer guard(t)
		samplePrep := &GitPreparation{
			IntentDigest:       p.ObservationCanonicalCases[0].Object.IntentDigest,
			RepositoryInstance: p.ObservationCanonicalCases[0].Object.RepositoryInstance,
			ChangedPaths:       []string{"a/b.go"},
		}
		sampleObs := p.ObservationCanonicalCases[0].Object.toGate()
		sampleWitness := &Witness{
			Candidate: map[string]any{
				"kind":      "git.commit",
				"algorithm": "sha1",
				"digest":    p.ObservationCanonicalCases[0].Object.Target,
			},
			Definition:  []byte("def"),
			Environment: []byte("env"),
			Artifact:    []byte("art"),
		}
		sampleCriterion := &Criterion{
			Work:        "W-hook",
			Observer:    "observer:test",
			Definition:  []byte("def"),
			Environment: []byte("env"),
		}

		cases := []struct {
			name  string
			setup func(t *testing.T) Binding
		}{
			{
				name: "prep_plus_witness_on_observer",
				setup: func(t *testing.T) Binding {
					b := Binding{
						ActorID: "observer:git", Role: "observer", PrincipalID: "principal:local",
						Commitment: strPtr("C-hook"), Witness: sampleWitness,
					}
					setGitPreparation(t, &b, samplePrep)
					return b
				},
			},
			{
				name: "prep_plus_criterion_on_verifier",
				setup: func(t *testing.T) Binding {
					b := Binding{
						ActorID: "verifier:test", Role: "verifier", PrincipalID: "principal:local",
						Commitment: strPtr("C-hook"), Criterion: sampleCriterion,
					}
					setGitPreparation(t, &b, samplePrep)
					return b
				},
			},
			{
				name: "obs_plus_witness_on_observer",
				setup: func(t *testing.T) Binding {
					b := Binding{
						ActorID: "observer:git", Role: "observer", PrincipalID: "principal:local",
						Commitment: strPtr("C-hook"), Witness: sampleWitness,
					}
					setGitObservation(t, &b, sampleObs)
					return b
				},
			},
			{
				name: "obs_plus_criterion_on_verifier",
				setup: func(t *testing.T) Binding {
					b := Binding{
						ActorID: "verifier:test", Role: "verifier", PrincipalID: "principal:local",
						Commitment: strPtr("C-hook"), Criterion: sampleCriterion,
					}
					setGitObservation(t, &b, sampleObs)
					return b
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				defer guard(t)
				env := newEHEnv(t, nil, "2026-11-18T12:00:00.000000Z")
				called := false
				if err := env.gate.Register(&ehStubOp{
					name: "test.hook",
					applyFn: func(_ Tentative, _ map[string]any, _ *ReadSet) (Outcome, error) {
						called = true
						return Outcome{}, nil
					},
				}); err != nil {
					t.Fatalf("Register: %v", err)
				}
				b := tc.setup(t)
				raw := encodeProposal(t, map[string]any{
					"v":             int64(1),
					"proposal_id":   "p-mix-" + tc.name,
					"commitment":    "C-hook",
					"base_revision": env.rev,
					"ops":           []any{map[string]any{"op": "test.hook"}},
					"justification": []any{},
				})
				_, err := env.gate.Admit(b, raw)
				requireErrorCode(t, err, "unauthenticated")
				if called {
					t.Fatal("Apply called despite mixed proofs")
				}
				snap, _ := env.store.Snapshot(nil)
				if snap.Revision != env.rev {
					t.Errorf("revision = %d, want %d", snap.Revision, env.rev)
				}
			})
		}
	})

	t.Run("ObservationObjectCanonicalParity", func(t *testing.T) {
		defer guard(t)
		for _, tc := range p.ObservationCanonicalCases {
			t.Run(tc.Name, func(t *testing.T) {
				defer guard(t)
				obs := tc.Object.toGate()
				obj := obs.Object()
				if len(obj) != 15 {
					t.Fatalf("len(Object()) = %d, want 15", len(obj))
				}
				raw, err := codec.Encode(obj)
				if err != nil {
					t.Fatalf("codec.Encode(Object()): %v", err)
				}
				if !bytes.Equal(raw, []byte(tc.CanonicalJSON)) {
					t.Errorf("canonical JSON = %s, want %s", raw, tc.CanonicalJSON)
				}
				sum := sha256.Sum256(raw)
				if gotHex := hex.EncodeToString(sum[:]); gotHex != tc.SHA256 {
					t.Errorf("sha256 = %s, want %s", gotHex, tc.SHA256)
				}
			})
		}
	})
}

// AC-2: Any Attachments entry gives unauthenticated.
func TestAC2_AttachmentsUnauthenticated(t *testing.T) {
	defer guard(t)

	p := readEHParity(t)
	prep := &GitPreparation{
		IntentDigest:       p.ObservationCanonicalCases[0].Object.IntentDigest,
		RepositoryInstance: p.ObservationCanonicalCases[0].Object.RepositoryInstance,
		ChangedPaths:       []string{"a/b.go"},
	}
	obs := p.ObservationCanonicalCases[0].Object.toGate()

	t.Run("BrokerPrepPassesWithoutAttachmentsAndFailsWithAttachments", func(t *testing.T) {
		defer guard(t)
		env := newEHEnv(t, nil, "2026-11-18T12:00:00.000000Z")
		if err := env.gate.Register(&ehStubOp{name: "test.attach"}); err != nil {
			t.Fatalf("Register: %v", err)
		}
		bBad := Binding{
			ActorID:     "broker:git",
			Role:        "broker",
			PrincipalID: "principal:local",
			Commitment:  strPtr("C-hook"),
			Assignment:  strPtr("F-1"),
			Attachments: map[string]any{"launcher": true},
		}
		setGitPreparation(t, &bBad, prep)
		_, err := env.gate.Admit(bBad, encodeProposal(t, map[string]any{
			"v": int64(1), "proposal_id": "p-att-1", "commitment": "C-hook",
			"base_revision": env.rev, "ops": []any{map[string]any{"op": "test.attach"}}, "justification": []any{},
		}))
		requireErrorCode(t, err, "unauthenticated")
		snap, _ := env.store.Snapshot(nil)
		if snap.Revision != env.rev {
			t.Fatalf("head revision = %d, want %d", snap.Revision, env.rev)
		}

		bGood := bBad
		bGood.Attachments = nil
		r, err := env.gate.Admit(bGood, encodeProposal(t, map[string]any{
			"v": int64(1), "proposal_id": "p-att-2", "commitment": "C-hook",
			"base_revision": env.rev, "ops": []any{map[string]any{"op": "test.attach"}}, "justification": []any{},
		}))
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("without attachments = (%+v, %v), want admitted", r, err)
		}
	})

	t.Run("ObserverObsFailsWithAttachments", func(t *testing.T) {
		defer guard(t)
		env := newEHEnv(t, nil, "2026-11-18T12:00:00.000000Z")
		if err := env.gate.Register(&ehStubOp{name: "test.attach"}); err != nil {
			t.Fatalf("Register: %v", err)
		}
		b := Binding{
			ActorID:     "observer:git",
			Role:        "observer",
			PrincipalID: "principal:local",
			Commitment:  strPtr("C-hook"),
			Assignment:  strPtr("T1"),
			Attachments: map[string]any{"unknown_nil": nil},
		}
		setGitObservation(t, &b, obs)
		_, err := env.gate.Admit(b, encodeProposal(t, map[string]any{
			"v": int64(1), "proposal_id": "p-att-obs", "commitment": "C-hook",
			"base_revision": env.rev, "ops": []any{map[string]any{"op": "test.attach"}}, "justification": []any{},
		}))
		requireErrorCode(t, err, "unauthenticated")
		snap, _ := env.store.Snapshot(nil)
		if snap.Revision != env.rev {
			t.Fatalf("head revision = %d, want %d", snap.Revision, env.rev)
		}
	})

	t.Run("PlainBindingWithAttachmentsFails", func(t *testing.T) {
		defer guard(t)
		env := newEHEnv(t, nil, "2026-11-18T12:00:00.000000Z")
		b := Binding{
			ActorID:     "principal:local",
			Role:        "principal",
			PrincipalID: "principal:local",
			Attachments: map[string]any{"extra": "x"},
		}
		_, err := env.gate.Admit(b, encodeProposal(t, map[string]any{
			"v": int64(1), "proposal_id": "p-att-plain", "commitment": "C-hook",
			"base_revision": env.rev, "ops": []any{map[string]any{"op": "commitment.edit", "id": "C-hook", "statement": "New"}}, "justification": []any{},
		}))
		requireErrorCode(t, err, "unauthenticated")
		snap, _ := env.store.Snapshot(nil)
		if snap.Revision != env.rev {
			t.Fatalf("head revision = %d, want %d", snap.Revision, env.rev)
		}
	})
}

// AC-3: A held op at or after its expiry gives approval_expired; otherwise the approval's
// read_versions are the reads sorted, with 0 for absent records, as the reference records them.
func TestAC3_HoldExpiryAndReadVersions(t *testing.T) {
	defer guard(t)

	const expiry = "2026-11-19T12:00:00.000000Z"

	t.Run("HoldSortedReadVersionsIncludingAbsentAndStaleCheck", func(t *testing.T) {
		defer guard(t)
		env := newEHEnv(t, nil, "2026-11-18T12:00:00.000000Z")
		bPrincipal := Binding{ActorID: "principal:local", Role: "principal", PrincipalID: "principal:local"}

		// Edit C-hook so C-hook has Changed=3 while W-hook keeps Changed=1.
		env.clock, _ = codec.ParseTime("2026-11-18T12:00:01.000000Z")
		editRec, err := env.gate.Admit(bPrincipal, encodeProposal(t, map[string]any{
			"v": int64(1), "proposal_id": "p-edit-hook", "commitment": "C-hook",
			"base_revision": env.rev,
			"ops":           []any{map[string]any{"op": "commitment.edit", "id": "C-hook", "statement": "Updated"}},
			"justification": []any{},
		}))
		if err != nil || editRec.Disposition != "admitted" {
			t.Fatalf("edit = (%+v, %v)", editRec, err)
		}
		env.rev = editRec.Revision

		var sawOpCount int
		if err := env.gate.Register(&ehStubOp{
			name: "test.hold_reads",
			applyFn: func(tent Tentative, _ map[string]any, _ *ReadSet) (Outcome, error) {
				sawOpCount = getTentativeOpCount(t, tent)
				var out Outcome
				setOutcomeHold(t, &out, &Hold{
					ExpiresAt: expiry,
					Reads:     []string{"Z-absent", "C-hook", "A-absent", "W-hook"},
				})
				return out, nil
			},
		}); err != nil {
			t.Fatalf("Register: %v", err)
		}

		bPlanner := Binding{
			ActorID: "planner:test", Role: "planner", PrincipalID: "principal:local",
			Commitment: strPtr("C-hook"),
		}
		env.clock, _ = codec.ParseTime("2026-11-18T12:00:02.000000Z")
		prop := map[string]any{
			"v": int64(1), "proposal_id": "p-hold-reads", "commitment": "C-hook",
			"base_revision": env.rev,
			"ops":           []any{map[string]any{"op": "test.hold_reads", "id": "G-1"}},
			"justification": []any{},
		}
		raw := encodeProposal(t, prop)
		parsed, err := ParseProposal(raw)
		if err != nil {
			t.Fatalf("ParseProposal: %v", err)
		}
		wantDigest, err := RequestDigest(bPlanner, parsed)
		if err != nil {
			t.Fatalf("RequestDigest: %v", err)
		}
		wantApprovalID := "a:" + wantDigest

		r, err := env.gate.Admit(bPlanner, raw)
		if err != nil {
			t.Fatalf("Admit hold: %v", err)
		}
		if sawOpCount != 1 {
			t.Errorf("Tentative.OpCount = %d, want 1", sawOpCount)
		}
		if r.Disposition != "pending" || r.Code != "needs_principal" {
			t.Fatalf("receipt = (%s, %s), want (pending, needs_principal)", r.Disposition, r.Code)
		}
		if !reflect.DeepEqual(r.Details, map[string]any{"approval_id": wantApprovalID}) {
			t.Errorf("receipt.Details = %v, want approval_id=%s", r.Details, wantApprovalID)
		}

		events, err := env.store.Events(env.rev+1, r.Revision)
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		if len(events) != 2 || events[0].Type != "ApprovalRequested" || events[1].Type != "ProposalReceipted" {
			t.Fatalf("events = %+v, want [ApprovalRequested, ProposalReceipted]", events)
		}
		wantVersions := []any{
			map[string]any{"key": "A-absent", "changed": int64(0)},
			map[string]any{"key": "C-hook", "changed": int64(3)},
			map[string]any{"key": "W-hook", "changed": int64(1)},
			map[string]any{"key": "Z-absent", "changed": int64(0)},
		}
		if got := events[0].Data["read_versions"]; !reflect.DeepEqual(got, wantVersions) {
			t.Errorf("ApprovalRequested.read_versions = %#v, want %#v", got, wantVersions)
		}

		snap, _ := env.store.Snapshot(nil)
		appRec, ok := snap.Projection.Record(wantApprovalID)
		if !ok || appRec.Kind != "Approval" || appRec.Fields["state"] != "pending" {
			t.Fatalf("Approval record = (%+v, %v)", appRec, ok)
		}
		if !reflect.DeepEqual(appRec.Fields["read_versions"], wantVersions) {
			t.Errorf("Approval.Fields[read_versions] = %#v, want %#v", appRec.Fields["read_versions"], wantVersions)
		}

		// Creating the previously absent ID A-absent makes the held approval stale when answered.
		c2, err := env.gate.Admit(bPrincipal, encodeProposal(t, map[string]any{
			"v": int64(1), "proposal_id": "p-create-absent", "commitment": "C-other",
			"base_revision": r.Revision,
			"ops": []any{map[string]any{
				"op": "commitment.create", "id": "C-other", "root": "A-absent", "statement": "Takes A-absent",
			}},
			"justification": []any{},
		}))
		if err != nil || c2.Disposition != "admitted" {
			t.Fatalf("create C-other = (%+v, %v)", c2, err)
		}
		ans, err := env.gate.Admit(bPrincipal, encodeProposal(t, map[string]any{
			"v": int64(1), "proposal_id": "p-ans-stale", "commitment": "C-hook",
			"base_revision": c2.Revision,
			"ops": []any{map[string]any{
				"op": "approval.answer", "id": wantApprovalID,
				"request_digest": wantDigest, "decision": "approve",
			}},
			"justification": []any{},
		}))
		if err != nil || ans.Disposition != "admitted" {
			t.Fatalf("answer stale = (%+v, %v)", ans, err)
		}
		if ans.Details["state"] != "stale" {
			t.Errorf("answer state = %v, want stale", ans.Details["state"])
		}
		snapAfter, _ := env.store.Snapshot(nil)
		originAfter, ok := snapAfter.Projection.Receipt(bPlanner.ActorID, "p-hold-reads")
		if !ok || originAfter.Disposition != "rejected" || originAfter.Code != "stale_base" {
			t.Fatalf("origin after stale answer = (%+v, %v)", originAfter, ok)
		}
	})

	t.Run("HoldAtOrAfterExpiryRejectsApprovalExpired", func(t *testing.T) {
		defer guard(t)
		expTime, err := codec.ParseTime(expiry)
		if err != nil {
			t.Fatalf("ParseTime(expiry): %v", err)
		}
		for _, tc := range []struct {
			name string
			at   string
		}{
			{name: "exact_expiry", at: expiry},
			{name: "one_microsecond_after", at: codec.FormatTime(expTime.Add(time.Microsecond))},
		} {
			t.Run(tc.name, func(t *testing.T) {
				defer guard(t)
				env := newEHEnv(t, nil, tc.at)
				if err := env.gate.Register(&ehStubOp{
					name: "test.hold_exp",
					applyFn: func(_ Tentative, _ map[string]any, _ *ReadSet) (Outcome, error) {
						var out Outcome
						setOutcomeHold(t, &out, &Hold{
							ExpiresAt: expiry,
							Reads:     []string{"C-hook"},
						})
						return out, nil
					},
				}); err != nil {
					t.Fatalf("Register: %v", err)
				}

				b := Binding{
					ActorID: "planner:test", Role: "planner", PrincipalID: "principal:local",
					Commitment: strPtr("C-hook"),
				}
				r, err := env.gate.Admit(b, encodeProposal(t, map[string]any{
					"v": int64(1), "proposal_id": "p-exp-" + tc.name, "commitment": "C-hook",
					"base_revision": env.rev,
					"ops":           []any{map[string]any{"op": "test.hold_exp"}},
					"justification": []any{},
				}))
				if err != nil {
					t.Fatalf("Admit: %v", err)
				}
				if r.Disposition != "rejected" || r.Code != "approval_expired" {
					t.Fatalf("receipt = (%s, %s), want (rejected, approval_expired)", r.Disposition, r.Code)
				}
				snap, _ := env.store.Snapshot(nil)
				if snap.Revision != env.rev+1 {
					t.Errorf("head revision = %d, want %d (single ProposalReceipted)", snap.Revision, env.rev+1)
				}
				if approvals := snap.Projection.ByKind("Approval"); len(approvals) != 0 {
					t.Errorf("approvals = %+v, want none", approvals)
				}
			})
		}
	})

	t.Run("TentativeOpCountMultiOp", func(t *testing.T) {
		defer guard(t)
		env := newEHEnv(t, nil, "2026-11-18T12:00:00.000000Z")
		// Every Apply call sees the proposal's size. The gate may call an
		// operator more than once (P1-04e runs it on the committed start and
		// again on tentative state), so count observations per op, not calls.
		observed := make(map[string]int)
		if err := env.gate.Register(&ehStubOp{
			name: "test.count",
			applyFn: func(tent Tentative, op map[string]any, _ *ReadSet) (Outcome, error) {
				n := fmt.Sprint(op["n"])
				if got := getTentativeOpCount(t, tent); got != 3 {
					t.Errorf("op %s observed OpCount %d, want 3", n, got)
				}
				observed[n]++
				return Outcome{}, nil
			},
		}); err != nil {
			t.Fatalf("Register: %v", err)
		}
		b := Binding{ActorID: "principal:local", Role: "principal", PrincipalID: "principal:local"}
		r, err := env.gate.Admit(b, encodeProposal(t, map[string]any{
			"v": int64(1), "proposal_id": "p-opcount", "commitment": "C-hook",
			"base_revision": env.rev,
			"ops": []any{
				map[string]any{"op": "test.count", "n": int64(1)},
				map[string]any{"op": "test.count", "n": int64(2)},
				map[string]any{"op": "test.count", "n": int64(3)},
			},
			"justification": []any{},
		}))
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("Admit = (%+v, %v)", r, err)
		}
		for _, n := range []string{"1", "2", "3"} {
			if observed[n] == 0 {
				t.Errorf("op %s was never observed; observed = %v", n, observed)
			}
		}
		if len(observed) != 3 {
			t.Errorf("observed ops = %v, want exactly 1, 2 and 3", observed)
		}
	})
}

// AC-4: Approving a request whose operator is an Approver emits its events in place of
// CommitmentActivated; its rejection rejects the answer with that code and leaves the approval pending.
func TestAC4_ApproverResolveAndReject(t *testing.T) {
	defer guard(t)

	const expiry = "2026-11-19T12:00:00.000000Z"

	t.Run("ApproveReplacesCommitmentActivatedAndRejectionKeepsPending", func(t *testing.T) {
		defer guard(t)
		reg := newFixtureRegistry(t)
		env := newEHEnv(t, reg, "2026-11-18T12:00:00.000000Z")

		rejectNext := true
		var approveCalls int
		var sawCommitment, sawActor, sawRole string
		var sawOpCount int
		var sawRequest map[string]any
		var sawArtifacts ArtifactStore

		op := &ehApproverOp{
			name: "test.approver_hold",
			applyFn: func(_ Tentative, _ map[string]any, _ *ReadSet) (Outcome, error) {
				var out Outcome
				setOutcomeHold(t, &out, &Hold{
					ExpiresAt: expiry,
					Reads:     []string{"C-hook"},
				})
				return out, nil
			},
			approveFn: func(tent Tentative, request map[string]any) (Outcome, error) {
				approveCalls++
				sawCommitment = tent.Commitment
				sawActor = tent.Binding.ActorID
				sawRole = tent.Binding.Role
				sawOpCount = getTentativeOpCount(t, tent)
				sawRequest = request
				sawArtifacts = tent.Artifacts
				if rejectNext {
					return Outcome{
						Rejection: &Rejection{
							Code:    "scope_mismatch",
							Details: map[string]any{"field": "paths"},
						},
					}, nil
				}
				return Outcome{
					Events: []codec.EventSpec{
						{
							Type:         "FixtureMarked",
							EventVersion: 1,
							Data: map[string]any{
								"id":         "M-grant",
								"commitment": tent.Commitment,
								"mark":       "approved-by-approver",
							},
						},
					},
				}, nil
			},
		}
		if err := env.gate.Register(op); err != nil {
			t.Fatalf("Register: %v", err)
		}

		bPlanner := Binding{
			ActorID: "planner:test", Role: "planner", PrincipalID: "principal:local",
			Commitment: strPtr("C-hook"),
		}
		bPrincipal := Binding{ActorID: "principal:local", Role: "principal", PrincipalID: "principal:local"}

		heldProp := map[string]any{
			"v": int64(1), "proposal_id": "p-approver-hold", "commitment": "C-hook",
			"base_revision": env.rev,
			"ops":           []any{map[string]any{"op": "test.approver_hold", "id": "G-hook", "scope": "narrow"}},
			"justification": []any{},
		}
		heldRaw := encodeProposal(t, heldProp)
		parsed, _ := ParseProposal(heldRaw)
		reqDigest, _ := RequestDigest(bPlanner, parsed)
		approvalID := "a:" + reqDigest

		rHold, err := env.gate.Admit(bPlanner, heldRaw)
		if err != nil || rHold.Disposition != "pending" {
			t.Fatalf("hold = (%+v, %v)", rHold, err)
		}

		// 1. Approver rejects -> answer receipt rejected with Approver's code, approval stays pending.
		env.clock, _ = codec.ParseTime("2026-11-18T12:00:01.000000Z")
		rReject, err := env.gate.Admit(bPrincipal, encodeProposal(t, map[string]any{
			"v": int64(1), "proposal_id": "p-ans-reject", "commitment": "C-hook",
			"base_revision": rHold.Revision,
			"ops": []any{map[string]any{
				"op": "approval.answer", "id": approvalID,
				"request_digest": reqDigest, "decision": "approve",
			}},
			"justification": []any{},
		}))
		if err != nil {
			t.Fatalf("Admit reject answer: %v", err)
		}
		if approveCalls != 1 {
			t.Fatalf("approveCalls = %d, want 1", approveCalls)
		}
		if rReject.Disposition != "rejected" || rReject.Code != "scope_mismatch" {
			t.Fatalf("reject answer receipt = (%s, %s), want (rejected, scope_mismatch)", rReject.Disposition, rReject.Code)
		}
		if !reflect.DeepEqual(rReject.Details, map[string]any{"field": "paths"}) {
			t.Errorf("reject answer details = %v, want {field: paths}", rReject.Details)
		}
		if rReject.Revision != rHold.Revision+1 {
			t.Errorf("reject answer revision = %d, want %d", rReject.Revision, rHold.Revision+1)
		}

		snapMid, _ := env.store.Snapshot(nil)
		appMid, ok := snapMid.Projection.Record(approvalID)
		if !ok || appMid.Fields["state"] != "pending" {
			t.Fatalf("approval after Approver rejection = (%+v, %v), want pending", appMid, ok)
		}
		originMid, ok := snapMid.Projection.Receipt(bPlanner.ActorID, "p-approver-hold")
		if !ok || originMid.Disposition != "pending" || originMid.Code != "needs_principal" {
			t.Fatalf("origin receipt after Approver rejection = (%+v, %v), want pending/needs_principal", originMid, ok)
		}
		if _, exists := snapMid.Projection.Record("M-grant"); exists {
			t.Fatal("M-grant should not exist after Approver rejection")
		}

		// 2. Approver succeeds on retry answer -> Approver events emitted in place of CommitmentActivated.
		rejectNext = false
		env.clock, _ = codec.ParseTime("2026-11-18T12:00:02.000000Z")
		rOK, err := env.gate.Admit(bPrincipal, encodeProposal(t, map[string]any{
			"v": int64(1), "proposal_id": "p-ans-ok", "commitment": "C-hook",
			"base_revision": rReject.Revision,
			"ops": []any{map[string]any{
				"op": "approval.answer", "id": approvalID,
				"request_digest": reqDigest, "decision": "approve",
			}},
			"justification": []any{},
		}))
		if err != nil {
			t.Fatalf("Admit accept answer: %v", err)
		}
		if approveCalls != 2 {
			t.Fatalf("approveCalls = %d, want 2", approveCalls)
		}
		if sawCommitment != "C-hook" || sawActor != "principal:local" || sawRole != "principal" || sawOpCount != 1 || sawArtifacts == nil {
			t.Errorf("Approve tentative = (commitment=%s actor=%s role=%s opCount=%d arts=%v)",
				sawCommitment, sawActor, sawRole, sawOpCount, sawArtifacts != nil)
		}
		wantReqOp := map[string]any{"op": "test.approver_hold", "id": "G-hook", "scope": "narrow"}
		if !reflect.DeepEqual(sawRequest, wantReqOp) {
			t.Errorf("Approve request = %#v, want %#v", sawRequest, wantReqOp)
		}
		if rOK.Disposition != "admitted" || rOK.Code != "ok" {
			t.Fatalf("accept answer receipt = (%s, %s), want (admitted, ok)", rOK.Disposition, rOK.Code)
		}
		if !reflect.DeepEqual(rOK.Details, map[string]any{"approval_id": approvalID, "state": "approved"}) {
			t.Errorf("accept answer details = %v", rOK.Details)
		}

		events, err := env.store.Events(rReject.Revision+1, rOK.Revision)
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		for _, ev := range events {
			if ev.Type == "CommitmentActivated" {
				t.Fatalf("CommitmentActivated was emitted despite Approver: %+v", events)
			}
		}
		if len(events) != 4 || events[0].Type != "ApprovalResolved" || events[1].Type != "FixtureMarked" ||
			events[2].Type != "ProposalReceipted" || events[3].Type != "ProposalReceipted" {
			t.Fatalf("unexpected batch events: %+v", events)
		}

		snapEnd, _ := env.store.Snapshot(nil)
		cRec, _ := snapEnd.Projection.Record("C-hook")
		if cRec.Fields["state"] != "proposed" {
			t.Errorf("C-hook state = %v, want proposed (no CommitmentActivated)", cRec.Fields["state"])
		}
		mRec, ok := snapEnd.Projection.Record("M-grant")
		if !ok || mRec.Fields["mark"] != "approved-by-approver" {
			t.Errorf("M-grant = (%+v, %v), want approved-by-approver", mRec, ok)
		}
		originFinal, ok := snapEnd.Projection.Receipt(bPlanner.ActorID, "p-approver-hold")
		if !ok || originFinal.Disposition != "admitted" || originFinal.Code != "ok" || originFinal.Revision != rOK.Revision {
			t.Errorf("origin final receipt = (%+v, %v), want admitted/ok at rev %d", originFinal, ok, rOK.Revision)
		}
	})

	t.Run("DenyDoesNotInvokeApprover", func(t *testing.T) {
		defer guard(t)
		env := newEHEnv(t, nil, "2026-11-18T12:00:00.000000Z")
		approveCalled := false
		if err := env.gate.Register(&ehApproverOp{
			name: "test.approver_deny",
			applyFn: func(_ Tentative, _ map[string]any, _ *ReadSet) (Outcome, error) {
				var out Outcome
				setOutcomeHold(t, &out, &Hold{ExpiresAt: expiry, Reads: []string{"C-hook"}})
				return out, nil
			},
			approveFn: func(_ Tentative, _ map[string]any) (Outcome, error) {
				approveCalled = true
				return Outcome{}, nil
			},
		}); err != nil {
			t.Fatalf("Register: %v", err)
		}
		bPlanner := Binding{
			ActorID: "planner:test", Role: "planner", PrincipalID: "principal:local",
			Commitment: strPtr("C-hook"),
		}
		bPrincipal := Binding{ActorID: "principal:local", Role: "principal", PrincipalID: "principal:local"}

		heldRaw := encodeProposal(t, map[string]any{
			"v": int64(1), "proposal_id": "p-hold-deny", "commitment": "C-hook",
			"base_revision": env.rev,
			"ops":           []any{map[string]any{"op": "test.approver_deny"}},
			"justification": []any{},
		})
		parsed, _ := ParseProposal(heldRaw)
		reqDigest, _ := RequestDigest(bPlanner, parsed)
		approvalID := "a:" + reqDigest

		rHold, err := env.gate.Admit(bPlanner, heldRaw)
		if err != nil || rHold.Disposition != "pending" {
			t.Fatalf("hold = (%+v, %v)", rHold, err)
		}
		rDeny, err := env.gate.Admit(bPrincipal, encodeProposal(t, map[string]any{
			"v": int64(1), "proposal_id": "p-ans-deny", "commitment": "C-hook",
			"base_revision": rHold.Revision,
			"ops": []any{map[string]any{
				"op": "approval.answer", "id": approvalID,
				"request_digest": reqDigest, "decision": "deny",
			}},
			"justification": []any{},
		}))
		if err != nil || rDeny.Disposition != "admitted" {
			t.Fatalf("deny answer = (%+v, %v)", rDeny, err)
		}
		if approveCalled {
			t.Fatal("Approve was called on deny")
		}
		snap, _ := env.store.Snapshot(nil)
		origin, _ := snap.Projection.Receipt(bPlanner.ActorID, "p-hold-deny")
		if origin.Disposition != "rejected" || origin.Code != "approval_denied" {
			t.Errorf("origin after deny = %+v, want rejected/approval_denied", origin)
		}
	})
}

// AC-5: Redelivery returns the earlier receipt for an exact retry, the finalized origin receipt
// after an answer, and ok=false for a new proposal, and never appends.
func TestAC5_RedeliveryLookup(t *testing.T) {
	defer guard(t)

	p := readEHParity(t)
	prep := &GitPreparation{
		IntentDigest:       p.ObservationCanonicalCases[0].Object.IntentDigest,
		RepositoryInstance: p.ObservationCanonicalCases[0].Object.RepositoryInstance,
		ChangedPaths:       []string{"a/b.go"},
	}

	t.Run("NewExactRetryAndBrokerWithoutProof", func(t *testing.T) {
		defer guard(t)
		env := newEHEnv(t, nil, "2026-11-18T12:00:00.000000Z")
		allowPrior := true
		var priorCalls int
		if err := env.gate.Register(&ehStubOp{
			name: "test.redeliv",
			priorAccess: func(_ store.Snapshot, _ map[string]any, _ Binding) bool {
				priorCalls++
				return allowPrior
			},
		}); err != nil {
			t.Fatalf("Register: %v", err)
		}

		bWithProof := Binding{
			ActorID: "broker:git", Role: "broker", PrincipalID: "principal:local",
			Commitment: strPtr("C-hook"), Assignment: strPtr("F-1"),
		}
		setGitPreparation(t, &bWithProof, prep)
		bNoProof := Binding{
			ActorID: "broker:git", Role: "broker", PrincipalID: "principal:local",
			Commitment: strPtr("C-hook"), Assignment: strPtr("F-1"),
		}

		raw := encodeProposal(t, map[string]any{
			"v": int64(1), "proposal_id": "p-redeliv-1", "commitment": "C-hook",
			"base_revision": env.rev,
			"ops":           []any{map[string]any{"op": "test.redeliv"}},
			"justification": []any{},
		})

		// Never submitted -> ok=false, never appends.
		snap0, _ := env.store.Snapshot(nil)
		got, ok, err := env.gate.Redelivery(bNoProof, raw)
		if err != nil || ok || got.ProposalID != "" {
			t.Fatalf("Redelivery(new) = (%+v, %v, %v), want (zero, false, nil)", got, ok, err)
		}
		snap1, _ := env.store.Snapshot(nil)
		if snap1.Revision != snap0.Revision || snap1.HeadHash != snap0.HeadHash {
			t.Fatalf("Redelivery(new) mutated store: (%d,%s) vs (%d,%s)", snap1.Revision, snap1.HeadHash, snap0.Revision, snap0.HeadHash)
		}

		// Commit via Admit (lost acknowledgment scenario).
		admitted, err := env.gate.Admit(bWithProof, raw)
		if err != nil || admitted.Disposition != "admitted" {
			t.Fatalf("Admit = (%+v, %v)", admitted, err)
		}
		snap2, _ := env.store.Snapshot(nil)

		// Exact retry with proof AND with proof omitted both return the committed receipt and append nothing.
		for _, tc := range []struct {
			name string
			b    Binding
		}{
			{name: "with_proof", b: bWithProof},
			{name: "proof_omitted", b: bNoProof},
		} {
			got, ok, err = env.gate.Redelivery(tc.b, raw)
			if err != nil || !ok || !reflect.DeepEqual(got, admitted) {
				t.Fatalf("Redelivery(%s) = (%+v, %v, %v), want (%+v, true, nil)", tc.name, got, ok, err, admitted)
			}
			snap3, _ := env.store.Snapshot(nil)
			if snap3.Revision != snap2.Revision || snap3.HeadHash != snap2.HeadHash {
				t.Fatalf("Redelivery(%s) mutated store", tc.name)
			}
		}

		// PriorAccess failure returns unauthenticated, ok=false.
		allowPrior = false
		priorCalls = 0
		_, ok, err = env.gate.Redelivery(bNoProof, raw)
		requireErrorCode(t, err, "unauthenticated")
		if ok || priorCalls != 1 {
			t.Errorf("PriorAccess deny = (ok=%v, calls=%d), want (false, 1)", ok, priorCalls)
		}

		// Different digest with same proposal_id returns id_conflict, ok=false, appends nothing.
		diffRaw := encodeProposal(t, map[string]any{
			"v": int64(1), "proposal_id": "p-redeliv-1", "commitment": "C-hook",
			"base_revision": env.rev,
			"ops":           []any{map[string]any{"op": "test.redeliv", "extra": int64(1)}},
			"justification": []any{},
		})
		_, ok, err = env.gate.Redelivery(bNoProof, diffRaw)
		requireErrorCode(t, err, "id_conflict")
		if ok {
			t.Error("Redelivery(id_conflict) returned ok=true")
		}
		snap4, _ := env.store.Snapshot(nil)
		if snap4.Revision != snap2.Revision || snap4.HeadHash != snap2.HeadHash {
			t.Fatal("Redelivery(id_conflict) mutated store")
		}
	})

	t.Run("FinalizedOriginReceiptAfterAnswer", func(t *testing.T) {
		defer guard(t)
		reg := newFixtureRegistry(t)
		env := newEHEnv(t, reg, "2026-11-18T12:00:00.000000Z")
		if err := env.gate.Register(&ehApproverOp{
			name: "test.hold_redeliv",
			applyFn: func(_ Tentative, _ map[string]any, _ *ReadSet) (Outcome, error) {
				var out Outcome
				setOutcomeHold(t, &out, &Hold{
					ExpiresAt: "2026-11-19T12:00:00.000000Z",
					Reads:     []string{"C-hook"},
				})
				return out, nil
			},
			approveFn: func(tent Tentative, _ map[string]any) (Outcome, error) {
				return Outcome{
					Events: []codec.EventSpec{{
						Type: "FixtureMarked", EventVersion: 1,
						Data: map[string]any{"id": "M-redeliv", "commitment": tent.Commitment, "mark": "ok"},
					}},
				}, nil
			},
		}); err != nil {
			t.Fatalf("Register: %v", err)
		}

		bPlanner := Binding{
			ActorID: "planner:test", Role: "planner", PrincipalID: "principal:local",
			Commitment: strPtr("C-hook"),
		}
		bPrincipal := Binding{ActorID: "principal:local", Role: "principal", PrincipalID: "principal:local"}

		heldRaw := encodeProposal(t, map[string]any{
			"v": int64(1), "proposal_id": "p-hold-redeliv", "commitment": "C-hook",
			"base_revision": env.rev,
			"ops":           []any{map[string]any{"op": "test.hold_redeliv"}},
			"justification": []any{},
		})
		parsed, _ := ParseProposal(heldRaw)
		reqDigest, _ := RequestDigest(bPlanner, parsed)
		approvalID := "a:" + reqDigest

		rPending, err := env.gate.Admit(bPlanner, heldRaw)
		if err != nil || rPending.Disposition != "pending" {
			t.Fatalf("hold = (%+v, %v)", rPending, err)
		}

		gotPending, ok, err := env.gate.Redelivery(bPlanner, heldRaw)
		if err != nil || !ok || !reflect.DeepEqual(gotPending, rPending) {
			t.Fatalf("Redelivery before answer = (%+v, %v, %v), want (%+v, true, nil)", gotPending, ok, err, rPending)
		}

		rAnswer, err := env.gate.Admit(bPrincipal, encodeProposal(t, map[string]any{
			"v": int64(1), "proposal_id": "p-ans-redeliv", "commitment": "C-hook",
			"base_revision": rPending.Revision,
			"ops": []any{map[string]any{
				"op": "approval.answer", "id": approvalID,
				"request_digest": reqDigest, "decision": "approve",
			}},
			"justification": []any{},
		}))
		if err != nil || rAnswer.Disposition != "admitted" {
			t.Fatalf("answer = (%+v, %v)", rAnswer, err)
		}
		snapAfter, _ := env.store.Snapshot(nil)

		gotFinal, ok, err := env.gate.Redelivery(bPlanner, heldRaw)
		if err != nil || !ok {
			t.Fatalf("Redelivery after answer = (%+v, %v, %v), want ok=true", gotFinal, ok, err)
		}
		if gotFinal.Disposition != "admitted" || gotFinal.Code != "ok" || gotFinal.Revision != rAnswer.Revision {
			t.Errorf("finalized origin receipt = %+v, want admitted/ok at rev %d", gotFinal, rAnswer.Revision)
		}
		if !reflect.DeepEqual(gotFinal.Details, map[string]any{"approval_id": approvalID}) {
			t.Errorf("finalized origin details = %v, want approval_id=%s", gotFinal.Details, approvalID)
		}
		snapFinal, _ := env.store.Snapshot(nil)
		if snapFinal.Revision != snapAfter.Revision || snapFinal.HeadHash != snapAfter.HeadHash {
			t.Fatal("Redelivery after answer mutated store")
		}
	})
}

// AC-6: AuthorizeAttempt releases only for the call that committed a new admitted receipt;
// a retry, a rejection and a proposal that is not exactly one effect.authorize (invalid_input) never release.
func TestAC6_AuthorizeAttemptCutoff(t *testing.T) {
	defer guard(t)

	p := readEHParity(t)
	prep := &GitPreparation{
		IntentDigest:       p.ObservationCanonicalCases[0].Object.IntentDigest,
		RepositoryInstance: p.ObservationCanonicalCases[0].Object.RepositoryInstance,
		ChangedPaths:       []string{"a/b.go"},
	}

	brokerBinding := func() Binding {
		b := Binding{
			ActorID: "broker:git", Role: "broker", PrincipalID: "principal:local",
			Commitment: strPtr("C-hook"), Assignment: strPtr("F-1"),
		}
		setGitPreparation(t, &b, prep)
		return b
	}

	t.Run("AdmitReleasesOnceThenRetryDoesNotRelease", func(t *testing.T) {
		defer guard(t)
		env := newEHEnv(t, nil, "2026-11-18T12:00:00.000000Z")
		if err := env.gate.Register(&ehStubOp{
			name: "effect.authorize",
			applyFn: func(_ Tentative, _ map[string]any, _ *ReadSet) (Outcome, error) {
				return Outcome{}, nil
			},
		}); err != nil {
			t.Fatalf("Register: %v", err)
		}

		b := brokerBinding()
		raw := encodeProposal(t, map[string]any{
			"v": int64(1), "proposal_id": "p-auth-once", "commitment": "C-hook",
			"base_revision": env.rev,
			"ops":           []any{map[string]any{"op": "effect.authorize", "id": "T1", "effect": "F-1"}},
			"justification": []any{},
		})

		r1, rel1, err := env.gate.AuthorizeAttempt(b, raw)
		if err != nil || !rel1 || r1.Disposition != "admitted" || r1.Code != "ok" {
			t.Fatalf("first AuthorizeAttempt = (%+v, rel=%v, %v), want admitted with release=true", r1, rel1, err)
		}
		snap1, _ := env.store.Snapshot(nil)

		r2, rel2, err := env.gate.AuthorizeAttempt(b, raw)
		if err != nil || rel2 || !reflect.DeepEqual(r2, r1) {
			t.Fatalf("second AuthorizeAttempt = (%+v, rel=%v, %v), want (%+v, rel=false, nil)", r2, rel2, err, r1)
		}
		snap2, _ := env.store.Snapshot(nil)
		if snap2.Revision != snap1.Revision || snap2.HeadHash != snap1.HeadHash {
			t.Fatal("retry AuthorizeAttempt mutated store")
		}
	})

	t.Run("RejectionNeverReleases", func(t *testing.T) {
		defer guard(t)
		env := newEHEnv(t, nil, "2026-11-18T12:00:00.000000Z")
		if err := env.gate.Register(&ehStubOp{
			name: "effect.authorize",
			applyFn: func(_ Tentative, _ map[string]any, _ *ReadSet) (Outcome, error) {
				return Outcome{Rejection: &Rejection{Code: "grant_revoked"}}, nil
			},
		}); err != nil {
			t.Fatalf("Register: %v", err)
		}

		b := brokerBinding()
		raw := encodeProposal(t, map[string]any{
			"v": int64(1), "proposal_id": "p-auth-rej", "commitment": "C-hook",
			"base_revision": env.rev,
			"ops":           []any{map[string]any{"op": "effect.authorize", "id": "T1", "effect": "F-1"}},
			"justification": []any{},
		})

		r1, rel1, err := env.gate.AuthorizeAttempt(b, raw)
		if err != nil || rel1 || r1.Disposition != "rejected" || r1.Code != "grant_revoked" {
			t.Fatalf("rejected AuthorizeAttempt = (%+v, rel=%v, %v), want rejected/grant_revoked with release=false", r1, rel1, err)
		}
		r2, rel2, err := env.gate.AuthorizeAttempt(b, raw)
		if err != nil || rel2 || !reflect.DeepEqual(r2, r1) {
			t.Fatalf("retry rejected AuthorizeAttempt = (%+v, rel=%v, %v), want (%+v, rel=false, nil)", r2, rel2, err, r1)
		}
	})

	t.Run("NotSoleEffectAuthorizeReturnsInvalidInputBeforeTransaction", func(t *testing.T) {
		defer guard(t)
		cases := []struct {
			name string
			ops  []any
		}{
			{
				name: "two_effect_authorize_ops",
				ops: []any{
					map[string]any{"op": "effect.authorize", "id": "T1", "effect": "F-1"},
					map[string]any{"op": "effect.authorize", "id": "T2", "effect": "F-1"},
				},
			},
			{
				name: "effect_authorize_plus_other",
				ops: []any{
					map[string]any{"op": "effect.authorize", "id": "T1", "effect": "F-1"},
					map[string]any{"op": "commitment.edit", "id": "C-hook", "statement": "X"},
				},
			},
			{
				name: "wrong_op_name",
				ops:  []any{map[string]any{"op": "commitment.edit", "id": "C-hook", "statement": "X"}},
			},
			{
				name: "non_object_string",
				ops:  []any{"effect.authorize"},
			},
			{
				name: "non_object_number",
				ops:  []any{int64(42)},
			},
			{
				name: "non_object_null",
				ops:  []any{nil},
			},
			{
				name: "missing_op_field",
				ops:  []any{map[string]any{"id": "T1"}},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				defer guard(t)
				env := newEHEnv(t, nil, "2026-11-18T12:00:00.000000Z")
				called := false
				if err := env.gate.Register(&ehStubOp{
					name: "effect.authorize",
					applyFn: func(_ Tentative, _ map[string]any, _ *ReadSet) (Outcome, error) {
						called = true
						return Outcome{}, nil
					},
				}); err != nil {
					t.Fatalf("Register: %v", err)
				}

				b := brokerBinding()
				// First commit a valid authorize under p-existing to verify invalid_input fires before id_conflict.
				validRaw := encodeProposal(t, map[string]any{
					"v": int64(1), "proposal_id": "p-existing", "commitment": "C-hook",
					"base_revision": env.rev,
					"ops":           []any{map[string]any{"op": "effect.authorize", "id": "T0", "effect": "F-1"}},
					"justification": []any{},
				})
				if _, rel, err := env.gate.AuthorizeAttempt(b, validRaw); err != nil || !rel {
					t.Fatalf("setup AuthorizeAttempt: rel=%v err=%v", rel, err)
				}
				snapBefore, _ := env.store.Snapshot(nil)
				called = false

				badRaw := encodeProposal(t, map[string]any{
					"v": int64(1), "proposal_id": "p-existing", "commitment": "C-hook",
					"base_revision": snapBefore.Revision,
					"ops":           tc.ops,
					"justification": []any{},
				})
				_, rel, err := env.gate.AuthorizeAttempt(b, badRaw)
				requireErrorCode(t, err, "invalid_input")
				if rel || called {
					t.Errorf("rel=%v called=%v, want both false", rel, called)
				}
				snapAfter, _ := env.store.Snapshot(nil)
				if snapAfter.Revision != snapBefore.Revision || snapAfter.HeadHash != snapBefore.HeadHash {
					t.Error("invalid AuthorizeAttempt mutated store")
				}
			})
		}
	})
}

// AC-7: ValidBranch and ValidGitPaths agree with the reference branch and git_paths
// on reference-generated cases.
func TestAC7_ValidBranchAndGitPaths(t *testing.T) {
	defer guard(t)

	p := readEHParity(t)

	t.Run("ValidBranch", func(t *testing.T) {
		defer guard(t)
		for _, tc := range p.BranchCases {
			t.Run(tc.Name, func(t *testing.T) {
				defer guard(t)
				if got := ValidBranch(tc.Input); got != tc.Valid {
					t.Errorf("ValidBranch(%q) = %v, want %v", tc.Input, got, tc.Valid)
				}
			})
		}
	})

	t.Run("ValidGitPaths", func(t *testing.T) {
		defer guard(t)
		for _, tc := range p.GitPathsCases {
			t.Run(tc.Name, func(t *testing.T) {
				defer guard(t)
				if got := ValidGitPaths(tc.Input); got != tc.Valid {
					t.Errorf("ValidGitPaths(%q) = %v, want %v", tc.Input, got, tc.Valid)
				}
			})
		}
	})
}

// AC-8 (baseline): P1-03's and P1-04a's tests still pass.
func TestAC8_ExistingGateTestsStillPass(t *testing.T) {
	defer guard(t)

	t.Run("P1_03_GateTests", TestAC5_P103GateTestsStillPass)
	t.Run("P1_04a_AC1_ProofValidationAndRoles", TestAC1_ProofValidationAndRoles)
	t.Run("P1_04a_AC2_ValidCandidate", TestAC2_ValidCandidate)
	t.Run("P1_04a_AC3_RedeliveryPriorAccess", TestAC3_RedeliveryPriorAccess)
}
