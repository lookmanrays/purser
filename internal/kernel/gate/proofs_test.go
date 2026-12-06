package gate

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/store"
)

type proofWitness struct {
	Candidate       map[string]any `json:"candidate"`
	DefinitionUTF8  string         `json:"definition_utf8"`
	EnvironmentUTF8 string         `json:"environment_utf8"`
	ArtifactUTF8    string         `json:"artifact_utf8"`
}

type proofCriterion struct {
	Work            string `json:"work"`
	Observer        string `json:"observer"`
	DefinitionUTF8  string `json:"definition_utf8"`
	EnvironmentUTF8 string `json:"environment_utf8"`
}

type proofBinding struct {
	ActorID     string          `json:"actor_id"`
	Role        string          `json:"role"`
	PrincipalID string          `json:"principal_id"`
	Commitment  *string         `json:"commitment"`
	Assignment  *string         `json:"assignment"`
	Witness     *proofWitness   `json:"witness"`
	Criterion   *proofCriterion `json:"criterion"`
}

type proofAuthCase struct {
	Name          string       `json:"name"`
	Binding       proofBinding `json:"binding"`
	ExpectedError string       `json:"expected_error"`
}

type proofCandidateCase struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
	Valid bool   `json:"valid"`
}

type proofParity struct {
	Comment           string               `json:"_comment"`
	DefinitionUTF8    string               `json:"definition_utf8"`
	EnvironmentUTF8   string               `json:"environment_utf8"`
	ReportUTF8        string               `json:"report_utf8"`
	CandidateCases    []proofCandidateCase `json:"candidate_cases"`
	AuthenticateCases []proofAuthCase      `json:"authenticate_cases"`
}

func normalizeProofNumbers(val any) any {
	switch v := val.(type) {
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i
		}
		if f, err := v.Float64(); err == nil {
			return f
		}
		return v.String()
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, child := range v {
			out[k] = normalizeProofNumbers(child)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = normalizeProofNumbers(child)
		}
		return out
	default:
		return val
	}
}

func readProofParity(t *testing.T) *proofParity {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "proofs", "parity.json"))
	if err != nil {
		t.Fatalf("read testdata/proofs/parity.json: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var p proofParity
	if err := dec.Decode(&p); err != nil {
		t.Fatalf("decode parity.json: %v", err)
	}
	for i := range p.CandidateCases {
		p.CandidateCases[i].Value = normalizeProofNumbers(p.CandidateCases[i].Value)
	}
	for i := range p.AuthenticateCases {
		if p.AuthenticateCases[i].Binding.Witness != nil {
			p.AuthenticateCases[i].Binding.Witness.Candidate = normalizeProofNumbers(
				p.AuthenticateCases[i].Binding.Witness.Candidate,
			).(map[string]any)
		}
	}
	return &p
}

// setWitness assigns w to b.Witness using reflection so tests compile against P1-03's
// Binding and enforce the typed *Witness field once P1-04a updates types.go.
func setWitness(t *testing.T, b *Binding, w *Witness) {
	t.Helper()
	f := reflect.ValueOf(b).Elem().FieldByName("Witness")
	if !f.IsValid() {
		t.Fatal("Binding missing Witness field")
	}
	want := reflect.TypeOf(w)
	if f.Type() != want {
		t.Fatalf("Binding.Witness has type %v, want %v", f.Type(), want)
	}
	f.Set(reflect.ValueOf(w))
}

// setCriterion assigns c to b.Criterion using reflection so tests compile against P1-03's
// Binding and enforce the typed *Criterion field once P1-04a updates types.go.
func setCriterion(t *testing.T, b *Binding, c *Criterion) {
	t.Helper()
	f := reflect.ValueOf(b).Elem().FieldByName("Criterion")
	if !f.IsValid() {
		t.Fatal("Binding missing Criterion field")
	}
	want := reflect.TypeOf(c)
	if f.Type() != want {
		t.Fatalf("Binding.Criterion has type %v, want %v", f.Type(), want)
	}
	f.Set(reflect.ValueOf(c))
}

func (pb proofBinding) toGate(t *testing.T) Binding {
	t.Helper()
	b := Binding{
		ActorID:     pb.ActorID,
		Role:        pb.Role,
		PrincipalID: pb.PrincipalID,
		Commitment:  pb.Commitment,
		Assignment:  pb.Assignment,
	}
	if pb.Witness != nil {
		setWitness(t, &b, &Witness{
			Candidate:   pb.Witness.Candidate,
			Definition:  []byte(pb.Witness.DefinitionUTF8),
			Environment: []byte(pb.Witness.EnvironmentUTF8),
			Artifact:    []byte(pb.Witness.ArtifactUTF8),
		})
	}
	if pb.Criterion != nil {
		setCriterion(t, &b, &Criterion{
			Work:        pb.Criterion.Work,
			Observer:    pb.Criterion.Observer,
			Definition:  []byte(pb.Criterion.DefinitionUTF8),
			Environment: []byte(pb.Criterion.EnvironmentUTF8),
		})
	}
	return b
}

type stubOp struct {
	name        string
	applyFn     func(t Tentative, op map[string]any, reads *ReadSet) (Outcome, error)
	priorAccess func(at store.Snapshot, op map[string]any, b Binding) bool
}

func (o *stubOp) Name() string { return o.name }

func (o *stubOp) Apply(t Tentative, op map[string]any, reads *ReadSet) (Outcome, error) {
	if o.applyFn != nil {
		return o.applyFn(t, op, reads)
	}
	return Outcome{}, nil
}

func (o *stubOp) PriorAccess(at store.Snapshot, op map[string]any, b Binding) bool {
	if o.priorAccess != nil {
		return o.priorAccess(at, op, b)
	}
	return true
}

type plainStubOp struct {
	name    string
	applyFn func(t Tentative, op map[string]any, reads *ReadSet) (Outcome, error)
}

func (o *plainStubOp) Name() string { return o.name }

func (o *plainStubOp) Apply(t Tentative, op map[string]any, reads *ReadSet) (Outcome, error) {
	if o.applyFn != nil {
		return o.applyFn(t, op, reads)
	}
	return Outcome{}, nil
}

func newProofEnv(t *testing.T) (*store.Store, *Gate, *fakeArtifactStore, int64) {
	t.Helper()
	s, w := newTestStore(t)
	ts, _ := codec.ParseTime(w.ClockByBatch[0])
	clock := func() time.Time { return ts }
	arts := newFakeArtifactStore()
	g := New(Options{
		Store:     s,
		Artifacts: arts,
		Clock:     clock,
	})
	if err := RegisterM1(g); err != nil {
		t.Fatalf("RegisterM1: %v", err)
	}
	b := bindingFromWire(w)
	r, err := g.Admit(b, encodeProposal(t, map[string]any{
		"v":             int64(1),
		"proposal_id":   "p-init-proof",
		"commitment":    "C-proof",
		"base_revision": int64(0),
		"ops": []any{map[string]any{
			"op":        "commitment.create",
			"id":        "C-proof",
			"root":      "W-root",
			"statement": "Initial",
		}},
		"justification": []any{},
	}))
	if err != nil || r.Disposition != "admitted" {
		t.Fatalf("init commitment = (%+v, %v)", r, err)
	}
	return s, g, arts, r.Revision
}

// AC-1: A witness or criterion byte field over 8 MiB, a proof on a wrong role,
// or an invalid candidate fails Admit with unauthenticated, no receipt and nothing in the artifact store.
func TestAC1_ProofValidationAndRoles(t *testing.T) {
	defer guard(t)

	p := readProofParity(t)

	t.Run("AuthenticateParity", func(t *testing.T) {
		defer guard(t)
		for _, tc := range p.AuthenticateCases {
			t.Run(tc.Name, func(t *testing.T) {
				defer guard(t)
				s, g, arts, rev := newProofEnv(t)
				called := false
				if err := g.Register(&plainStubOp{
					name: "test.proof",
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

				b := tc.Binding.toGate(t)
				raw := encodeProposal(t, map[string]any{
					"v":             int64(1),
					"proposal_id":   "p-auth-" + tc.Name,
					"commitment":    "C-proof",
					"base_revision": rev,
					"ops":           []any{map[string]any{"op": "test.proof", "id": "C-proof"}},
					"justification": []any{},
				})
				r, err := g.Admit(b, raw)
				if tc.ExpectedError != "" {
					requireErrorCode(t, err, tc.ExpectedError)
					if called {
						t.Errorf("%s: operator Apply was called despite %s", tc.Name, tc.ExpectedError)
					}
					snap, snapErr := s.Snapshot(nil)
					if snapErr != nil {
						t.Fatalf("Snapshot: %v", snapErr)
					}
					if snap.Revision != rev {
						t.Errorf("%s: head revision changed from %d to %d", tc.Name, rev, snap.Revision)
					}
					if len(arts.data) != 0 {
						t.Errorf("%s: artifact store has %d entries, want 0", tc.Name, len(arts.data))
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

	t.Run("MaxProofBytesBoundary", func(t *testing.T) {
		defer guard(t)

		validCand := p.CandidateCases[0].Value.(map[string]any)
		exact := make([]byte, MaxProofBytes)
		over := make([]byte, MaxProofBytes+1)

		for _, field := range []string{"definition", "environment", "artifact"} {
			t.Run("WitnessOver_"+field, func(t *testing.T) {
				defer guard(t)
				s, g, arts, rev := newProofEnv(t)
				if err := g.Register(&plainStubOp{name: "test.proof"}); err != nil {
					t.Fatalf("Register: %v", err)
				}
				c := "C-proof"
				b := Binding{
					ActorID:     "observer:test",
					Role:        "observer",
					PrincipalID: principal,
					Commitment:  &c,
				}
				w := &Witness{
					Candidate:   validCand,
					Definition:  []byte(p.DefinitionUTF8),
					Environment: []byte(p.EnvironmentUTF8),
					Artifact:    []byte(p.ReportUTF8),
				}
				switch field {
				case "definition":
					w.Definition = over
				case "environment":
					w.Environment = over
				case "artifact":
					w.Artifact = over
				}
				setWitness(t, &b, w)

				_, err := g.Admit(b, encodeProposal(t, map[string]any{
					"v":             int64(1),
					"proposal_id":   "p-w-over-" + field,
					"commitment":    "C-proof",
					"base_revision": rev,
					"ops":           []any{map[string]any{"op": "test.proof", "id": "C-proof"}},
					"justification": []any{},
				}))
				requireErrorCode(t, err, "unauthenticated")

				snap, snapErr := s.Snapshot(nil)
				if snapErr != nil {
					t.Fatalf("Snapshot: %v", snapErr)
				}
				if snap.Revision != rev {
					t.Errorf("head revision changed from %d to %d", rev, snap.Revision)
				}
				if len(arts.data) != 0 {
					t.Errorf("artifact store has %d entries, want 0", len(arts.data))
				}
			})
		}

		for _, field := range []string{"definition", "environment"} {
			t.Run("CriterionOver_"+field, func(t *testing.T) {
				defer guard(t)
				s, g, arts, rev := newProofEnv(t)
				if err := g.Register(&plainStubOp{name: "test.proof"}); err != nil {
					t.Fatalf("Register: %v", err)
				}
				c := "C-proof"
				b := Binding{
					ActorID:     "verifier:test",
					Role:        "verifier",
					PrincipalID: principal,
					Commitment:  &c,
				}
				cr := &Criterion{
					Work:        "W-root",
					Observer:    "observer:test",
					Definition:  []byte(p.DefinitionUTF8),
					Environment: []byte(p.EnvironmentUTF8),
				}
				if field == "definition" {
					cr.Definition = over
				} else {
					cr.Environment = over
				}
				setCriterion(t, &b, cr)

				_, err := g.Admit(b, encodeProposal(t, map[string]any{
					"v":             int64(1),
					"proposal_id":   "p-c-over-" + field,
					"commitment":    "C-proof",
					"base_revision": rev,
					"ops":           []any{map[string]any{"op": "test.proof", "id": "C-proof"}},
					"justification": []any{},
				}))
				requireErrorCode(t, err, "unauthenticated")

				snap, snapErr := s.Snapshot(nil)
				if snapErr != nil {
					t.Fatalf("Snapshot: %v", snapErr)
				}
				if snap.Revision != rev {
					t.Errorf("head revision changed from %d to %d", rev, snap.Revision)
				}
				if len(arts.data) != 0 {
					t.Errorf("artifact store has %d entries, want 0", len(arts.data))
				}
			})
		}

		t.Run("ExactMaxProofBytesAllowed", func(t *testing.T) {
			defer guard(t)
			_, g, _, rev := newProofEnv(t)
			if err := g.Register(&plainStubOp{name: "test.proof"}); err != nil {
				t.Fatalf("Register: %v", err)
			}
			c := "C-proof"

			obsB := Binding{ActorID: "observer:test", Role: "observer", PrincipalID: principal, Commitment: &c}
			setWitness(t, &obsB, &Witness{
				Candidate:   validCand,
				Definition:  exact,
				Environment: exact,
				Artifact:    exact,
			})
			r, err := g.Admit(obsB, encodeProposal(t, map[string]any{
				"v": int64(1), "proposal_id": "p-w-exact", "commitment": "C-proof", "base_revision": rev,
				"ops": []any{map[string]any{"op": "test.proof"}}, "justification": []any{},
			}))
			if err != nil || r.Disposition != "admitted" {
				t.Fatalf("observer exact MaxProofBytes = (%+v, %v), want admitted", r, err)
			}

			verB := Binding{ActorID: "verifier:test", Role: "verifier", PrincipalID: principal, Commitment: &c}
			setCriterion(t, &verB, &Criterion{
				Work:        "W-root",
				Observer:    "observer:test",
				Definition:  exact,
				Environment: exact,
			})
			r, err = g.Admit(verB, encodeProposal(t, map[string]any{
				"v": int64(1), "proposal_id": "p-c-exact", "commitment": "C-proof", "base_revision": r.Revision,
				"ops": []any{map[string]any{"op": "test.proof"}}, "justification": []any{},
			}))
			if err != nil || r.Disposition != "admitted" {
				t.Fatalf("verifier exact MaxProofBytes = (%+v, %v), want admitted", r, err)
			}
		})
	})
}

// AC-2: ValidCandidate accepts exactly git.commit with sha1 (40) or sha256 (64)
// lowercase hex and artifact.bytes with sha256 (64).
func TestAC2_ValidCandidate(t *testing.T) {
	defer guard(t)

	p := readProofParity(t)
	for _, tc := range p.CandidateCases {
		t.Run(tc.Name, func(t *testing.T) {
			defer guard(t)
			if got := ValidCandidate(tc.Value); got != tc.Valid {
				t.Errorf("ValidCandidate(%s) = %v, want %v", tc.Name, got, tc.Valid)
			}
		})
	}

	t.Run("NilValue", func(t *testing.T) {
		defer guard(t)
		if ValidCandidate(nil) {
			t.Error("ValidCandidate(nil) = true, want false")
		}
	})
}

// AC-3: Redelivering a receipt asks every op whose operator implements PriorAccess,
// with the snapshot at the receipt's revision: false gives unauthenticated and appends
// nothing, true returns the receipt, and receipts with codes bad_revision, invalid_op,
// unknown_op, forbidden and not_found skip the check.
func TestAC3_RedeliveryPriorAccess(t *testing.T) {
	defer guard(t)

	t.Run("ChecksSnapshotAtReceiptRevision", func(t *testing.T) {
		defer guard(t)
		s, g, _, rev := newProofEnv(t)

		var calls int
		var gotAtRevision int64
		var gotStatement any
		var gotActor string
		var gotOpName any
		allow := true

		op := &stubOp{
			name: "test.prior",
			priorAccess: func(at store.Snapshot, op map[string]any, b Binding) bool {
				calls++
				gotAtRevision = at.Revision
				if rec, ok := at.Projection.Record("C-proof"); ok {
					gotStatement = rec.Fields["statement"]
				}
				gotActor = b.ActorID
				gotOpName = op["op"]
				return allow
			},
		}
		if err := g.Register(op); err != nil {
			t.Fatalf("Register: %v", err)
		}

		b := Binding{ActorID: principal, Role: "principal", PrincipalID: principal}
		prop := encodeProposal(t, map[string]any{
			"v":             int64(1),
			"proposal_id":   "p-prior-1",
			"commitment":    "C-proof",
			"base_revision": rev,
			"ops":           []any{map[string]any{"op": "test.prior", "id": "C-proof"}},
			"justification": []any{},
		})
		accepted, err := g.Admit(b, prop)
		if err != nil || accepted.Disposition != "admitted" {
			t.Fatalf("first Admit = (%+v, %v)", accepted, err)
		}

		// Advance head past accepted.Revision and mutate C-proof.
		edited, err := g.Admit(b, encodeProposal(t, map[string]any{
			"v":             int64(1),
			"proposal_id":   "p-edit-after",
			"commitment":    "C-proof",
			"base_revision": accepted.Revision,
			"ops": []any{map[string]any{
				"op":        "commitment.edit",
				"id":        "C-proof",
				"statement": "Updated",
			}},
			"justification": []any{},
		}))
		if err != nil || edited.Disposition != "admitted" {
			t.Fatalf("edit Admit = (%+v, %v)", edited, err)
		}
		headBefore := edited.Revision

		// True -> returns receipt, asks with snapshot at accepted.Revision, appends nothing.
		calls = 0
		allow = true
		redeliv, err := g.Admit(b, prop)
		if err != nil {
			t.Fatalf("redelivery (allow=true) failed: %v", err)
		}
		if calls != 1 {
			t.Errorf("PriorAccess calls = %d, want 1", calls)
		}
		if gotAtRevision != accepted.Revision {
			t.Errorf("PriorAccess snapshot revision = %d, want %d (head=%d)", gotAtRevision, accepted.Revision, headBefore)
		}
		if gotStatement != "Initial" {
			t.Errorf("PriorAccess snapshot C-proof statement = %v, want %q", gotStatement, "Initial")
		}
		if gotActor != principal || gotOpName != "test.prior" {
			t.Errorf("PriorAccess args = (%q, %v), want (%q, %q)", gotActor, gotOpName, principal, "test.prior")
		}
		if !reflect.DeepEqual(redeliv, accepted) {
			t.Errorf("redelivery receipt = %+v, want %+v", redeliv, accepted)
		}
		snap, err := s.Snapshot(nil)
		if err != nil || snap.Revision != headBefore {
			t.Fatalf("head revision = (%d, %v), want %d", snap.Revision, err, headBefore)
		}

		// False -> unauthenticated, appends nothing.
		calls = 0
		allow = false
		_, err = g.Admit(b, prop)
		requireErrorCode(t, err, "unauthenticated")
		if calls != 1 {
			t.Errorf("PriorAccess calls = %d, want 1", calls)
		}
		snap, err = s.Snapshot(nil)
		if err != nil || snap.Revision != headBefore {
			t.Fatalf("head revision changed on unauthenticated redelivery: (%d, %v) != %d", snap.Revision, err, headBefore)
		}
	})

	t.Run("MultiOpAsksEveryPriorAccessOp", func(t *testing.T) {
		defer guard(t)
		s, g, _, rev := newProofEnv(t)

		var allowA, allowB bool
		var callsA, callsB int
		if err := g.Register(&stubOp{
			name: "test.prior.a",
			priorAccess: func(_ store.Snapshot, _ map[string]any, _ Binding) bool {
				callsA++
				return allowA
			},
		}); err != nil {
			t.Fatalf("Register a: %v", err)
		}
		if err := g.Register(&stubOp{
			name: "test.prior.b",
			priorAccess: func(_ store.Snapshot, _ map[string]any, _ Binding) bool {
				callsB++
				return allowB
			},
		}); err != nil {
			t.Fatalf("Register b: %v", err)
		}
		if err := g.Register(&plainStubOp{name: "test.plain"}); err != nil {
			t.Fatalf("Register plain: %v", err)
		}

		b := Binding{ActorID: principal, Role: "principal", PrincipalID: principal}
		prop := encodeProposal(t, map[string]any{
			"v":             int64(1),
			"proposal_id":   "p-multi-prior",
			"commitment":    "C-proof",
			"base_revision": rev,
			"ops": []any{
				map[string]any{"op": "test.prior.a"},
				map[string]any{"op": "test.plain"},
				map[string]any{"op": "test.prior.b"},
			},
			"justification": []any{},
		})
		accepted, err := g.Admit(b, prop)
		if err != nil || accepted.Disposition != "admitted" {
			t.Fatalf("Admit = (%+v, %v)", accepted, err)
		}
		head := accepted.Revision

		// Both true -> returns receipt and calls both PriorAccess operators.
		callsA, callsB = 0, 0
		allowA, allowB = true, true
		got, err := g.Admit(b, prop)
		if err != nil || !reflect.DeepEqual(got, accepted) {
			t.Fatalf("redelivery (true, true) = (%+v, %v), want %+v", got, err, accepted)
		}
		if callsA != 1 || callsB != 1 {
			t.Errorf("PriorAccess calls = (%d, %d), want (1, 1)", callsA, callsB)
		}

		// Second op returns false -> unauthenticated, appends nothing.
		callsA, callsB = 0, 0
		allowA, allowB = true, false
		_, err = g.Admit(b, prop)
		requireErrorCode(t, err, "unauthenticated")
		if callsA != 1 || callsB != 1 {
			t.Errorf("PriorAccess calls on (true, false) = (%d, %d), want (1, 1)", callsA, callsB)
		}

		// First op returns false -> unauthenticated, appends nothing.
		callsA, callsB = 0, 0
		allowA, allowB = false, true
		_, err = g.Admit(b, prop)
		requireErrorCode(t, err, "unauthenticated")

		snap, err := s.Snapshot(nil)
		if err != nil || snap.Revision != head {
			t.Fatalf("head revision = (%d, %v), want %d", snap.Revision, err, head)
		}
	})

	t.Run("SkipCodesSkipPriorAccessAndNonSkipEnforceIt", func(t *testing.T) {
		defer guard(t)
		s, g, _, rev := newProofEnv(t)

		var calls int
		allow := true
		rejectCode := ""

		op := &stubOp{
			name: "test.prior",
			applyFn: func(_ Tentative, _ map[string]any, _ *ReadSet) (Outcome, error) {
				if rejectCode != "" {
					return Outcome{Rejection: &Rejection{Code: rejectCode}}, nil
				}
				return Outcome{}, nil
			},
			priorAccess: func(_ store.Snapshot, _ map[string]any, _ Binding) bool {
				calls++
				return allow
			},
		}
		if err := g.Register(op); err != nil {
			t.Fatalf("Register: %v", err)
		}

		b := Binding{ActorID: principal, Role: "principal", PrincipalID: principal}
		skipCases := []struct {
			name     string
			wantCode string
			baseOff  int64
			opName   string
			opCode   string
		}{
			{"bad_revision", "bad_revision", 99, "test.prior", ""},
			{"invalid_op", "invalid_op", 0, "test.prior", "invalid_op"},
			{"unknown_op", "unknown_op", 0, "test.nonexistent", ""},
			{"forbidden", "forbidden", 0, "test.prior", "forbidden"},
			{"not_found", "not_found", 0, "test.prior", "not_found"},
		}

		for _, tc := range skipCases {
			rejectCode = tc.opCode
			raw := encodeProposal(t, map[string]any{
				"v":             int64(1),
				"proposal_id":   "p-skip-" + tc.name,
				"commitment":    "C-proof",
				"base_revision": rev + tc.baseOff,
				"ops":           []any{map[string]any{"op": tc.opName}},
				"justification": []any{},
			})
			rec, err := g.Admit(b, raw)
			if err != nil {
				t.Fatalf("%s Admit: %v", tc.name, err)
			}
			if rec.Disposition != "rejected" || rec.Code != tc.wantCode {
				t.Fatalf("%s = (%s, %s), want (rejected, %s)", tc.name, rec.Disposition, rec.Code, tc.wantCode)
			}
			rev = rec.Revision

			calls = 0
			allow = false
			redeliv, err := g.Admit(b, raw)
			if err != nil {
				t.Fatalf("%s redelivery failed (expected skip): %v", tc.name, err)
			}
			if calls != 0 {
				t.Errorf("%s redelivery called PriorAccess %d times, want 0", tc.name, calls)
			}
			if !reflect.DeepEqual(redeliv, rec) {
				t.Errorf("%s redelivery = %+v, want %+v", tc.name, redeliv, rec)
			}
			snap, snapErr := s.Snapshot(nil)
			if snapErr != nil || snap.Revision != rev {
				t.Fatalf("%s head revision = (%d, %v), want %d", tc.name, snap.Revision, snapErr, rev)
			}
		}

		// Non-skip rejection code (e.g. id_exists) MUST invoke PriorAccess on redelivery.
		rejectCode = "id_exists"
		nonSkipRaw := encodeProposal(t, map[string]any{
			"v":             int64(1),
			"proposal_id":   "p-noskip-idexists",
			"commitment":    "C-proof",
			"base_revision": rev,
			"ops":           []any{map[string]any{"op": "test.prior"}},
			"justification": []any{},
		})
		rec, err := g.Admit(b, nonSkipRaw)
		if err != nil || rec.Disposition != "rejected" || rec.Code != "id_exists" {
			t.Fatalf("id_exists = (%+v, %v)", rec, err)
		}
		head := rec.Revision

		calls = 0
		allow = false
		_, err = g.Admit(b, nonSkipRaw)
		requireErrorCode(t, err, "unauthenticated")
		if calls != 1 {
			t.Errorf("non-skip PriorAccess calls (allow=false) = %d, want 1", calls)
		}

		calls = 0
		allow = true
		redeliv, err := g.Admit(b, nonSkipRaw)
		if err != nil || !reflect.DeepEqual(redeliv, rec) {
			t.Fatalf("non-skip redelivery (allow=true) = (%+v, %v), want %+v", redeliv, err, rec)
		}
		if calls != 1 {
			t.Errorf("non-skip PriorAccess calls (allow=true) = %d, want 1", calls)
		}
		snap, err := s.Snapshot(nil)
		if err != nil || snap.Revision != head {
			t.Fatalf("head revision = (%d, %v), want %d", snap.Revision, err, head)
		}
	})
}

// AC-5 (baseline): P1-03's tests still pass.
func TestAC5_P103GateTestsStillPass(t *testing.T) {
	defer guard(t)

	t.Run("AC1_WireAdmissionReplies", TestAC1_WireAdmissionReplies)
	t.Run("AC2_IndependentCaseBranches", TestAC2_IndependentCaseBranches)
	t.Run("AC3_RedeliveryReturnsSameReceiptAppendsNothing", TestAC3_RedeliveryReturnsSameReceiptAppendsNothing)
	t.Run("AC4_DifferentDigestReturnsIDConflictAppendsNothing", TestAC4_DifferentDigestReturnsIDConflictAppendsNothing)
	t.Run("AC5_ReadDependencyChangeVsUnrelatedChange", TestAC5_ReadDependencyChangeVsUnrelatedChange)
	t.Run("AC6_ErrorPrecedence", TestAC6_ErrorPrecedence)
	t.Run("AC7_ApprovalAnsweredAtExpiryResolvesAsExpired", TestAC7_ApprovalAnsweredAtExpiryResolvesAsExpired)
	t.Run("AC8_FailingMultiOpBatchSavesNoDomainEvents", TestAC8_FailingMultiOpBatchSavesNoDomainEvents)
	t.Run("AC9_NonObjectOpEntries", TestAC9_NonObjectOpEntries)
	t.Run("AC10_TentativeUsesStoreRegistry", TestAC10_TentativeUsesStoreRegistry)
	t.Run("Negative_InvalidProposals", TestNegative_InvalidProposals)
	t.Run("Negative_InvalidBindings", TestNegative_InvalidBindings)
	t.Run("Negative_InvalidOps", TestNegative_InvalidOps)
}
