package work

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/artifacts"
	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/store"
	"github.com/lookmanrays/purser/internal/testvectors"
)

// AC-1: The lifecycle steps before closure produce the receipts and record fields the trace requires.
func TestAC1_LifecycleBeforeClosure(t *testing.T) {
	defer guard(t)

	p := readParity(t)

	t.Run("LifecycleTraceParity", func(t *testing.T) {
		defer guard(t)
		env := newWorkTestEnv(t)
		env.activateCommitment(t)

		ts, err := codec.ParseTime(env.wire.ClockByBatch[2])
		if err != nil {
			t.Fatalf("ParseTime: %v", err)
		}
		env.clockTime = ts

		for _, step := range p.LifecycleTrace {
			b := step.Binding.toGate(t)
			r, err := env.admit(t, b, step.Proposal)
			if err != nil {
				t.Fatalf("step %s Admit error: %v", step.Name, err)
			}
			assertReceiptEquals(t, r, step.ExpectedReceipt)

			snap := env.snapshot(t)
			for id, want := range step.ExpectedRecords {
				got, ok := snap.Projection.Record(id)
				if !ok {
					t.Fatalf("step %s: record %s missing", step.Name, id)
				}
				if got.ID != want.ID || got.Kind != want.Kind || got.Commitment != want.Commitment ||
					got.Changed != want.Changed || !reflect.DeepEqual(got.Fields, want.Fields) {
					t.Errorf("step %s record %s = %+v, want %+v", step.Name, id, got, want)
				}
			}
		}

		snap := env.snapshot(t)
		edges := snap.Projection.EdgesTo("child_of", "W-notify")
		if len(edges) != 3 {
			t.Fatalf("child_of edges to W-notify = %+v, want 3 children", edges)
		}
		gotChildren := []string{edges[0].FromID, edges[1].FromID, edges[2].FromID}
		wantChildren := []string{"W1", "W2", "W3"}
		if !reflect.DeepEqual(gotChildren, wantChildren) {
			t.Errorf("child_of W-notify children = %v, want %v", gotChildren, wantChildren)
		}

		// Verify witness blobs staged by observation.record are readable and verified.
		for _, dig := range []string{p.DefinitionSHA256, p.EnvironmentSHA256, p.ReportSHA256} {
			ok, err := env.artifacts.Has(dig)
			if err != nil || !ok {
				t.Errorf("artifacts.Has(%s) = (%v, %v), want (true, nil)", dig, ok, err)
			}
		}
	})

	t.Run("CoverageAnyKOfNAndArtifactCandidateAndWaiverAndVerifierEnrollment", func(t *testing.T) {
		defer guard(t)
		env := newWorkTestEnv(t)
		rev := env.activateCommitment(t)
		planner := env.roleBinding("planner", "planner:test", "C-notify", nil)
		owner := env.ownerBinding()

		r, err := env.admitOp(t, planner, "C-notify", "p-c1", rev,
			map[string]any{"op": OpWorkCreate, "id": "W1", "parent": "W-root", "title": "One"},
			map[string]any{"op": OpWorkCreate, "id": "W2", "parent": "W-root", "title": "Two"},
			map[string]any{"op": OpWorkCoverage, "id": "W-root", "kind": "any", "k": nil},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("create+coverage(any) = (%+v, %v)", r, err)
		}
		rev = r.Revision

		r, err = env.admitOp(t, planner, "C-notify", "p-c2", rev,
			map[string]any{"op": OpWorkCoverage, "id": "W-root", "kind": "k_of_n", "k": int64(2)},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("coverage(k_of_n) = (%+v, %v)", r, err)
		}
		rev = r.Revision

		// Trusted verifier enrollment via Criterion
		assignO := "O-prefs"
		verifierEnroll := env.roleBinding("verifier", "verifier:test", "C-notify", &assignO)
		setCriterion(t, &verifierEnroll, &gate.Criterion{
			Work:        "W1",
			Observer:    "observer:test",
			Definition:  []byte(p.DefinitionUTF8),
			Environment: []byte(p.EnvironmentUTF8),
		})
		r, err = env.admitOp(t, verifierEnroll, "C-notify", "p-enroll", rev,
			map[string]any{
				"op":                 OpObligationSet,
				"id":                 "O-prefs",
				"work":               "W1",
				"version":            int64(1),
				"title":              "Enrolled check",
				"observer":           "observer:test",
				"verifier":           "verifier:test",
				"definition_sha256":  p.DefinitionSHA256,
				"environment_sha256": p.EnvironmentSHA256,
			},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("verifier enrollment = (%+v, %v)", r, err)
		}
		rev = r.Revision

		// Principal replaces obligation at version 2
		r, err = env.admitOp(t, owner, "C-notify", "p-ob-v2", rev,
			map[string]any{
				"op":                 OpObligationSet,
				"id":                 "O-prefs",
				"work":               "W1",
				"version":            int64(2),
				"title":              "Enrolled check v2",
				"observer":           "observer:test",
				"verifier":           "verifier:test",
				"definition_sha256":  p.DefinitionSHA256,
				"environment_sha256": p.EnvironmentSHA256,
			},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("obligation v2 = (%+v, %v)", r, err)
		}
		rev = r.Revision

		// Assign W1 and let executor create a direct child and submit artifact.bytes candidate
		r, err = env.admitOp(t, planner, "C-notify", "p-as", rev,
			map[string]any{"op": OpWorkAssign, "id": "AS-first", "work": "W1", "executor": "executor:test"},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("assign = (%+v, %v)", r, err)
		}
		rev = r.Revision

		asgID := "AS-first"
		execB := env.roleBinding("executor", "executor:test", "C-notify", &asgID)
		r, err = env.admitOp(t, execB, "C-notify", "p-exec-child", rev,
			map[string]any{"op": OpWorkCreate, "id": "W-child", "parent": "W1", "title": "Subtask"},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("executor child create = (%+v, %v)", r, err)
		}
		rev = r.Revision

		blob := []byte("candidate-artifact-bytes")
		blobDig, err := env.artifacts.Put(blob)
		if err != nil {
			t.Fatalf("artifacts.Put: %v", err)
		}
		cand := map[string]any{"kind": "artifact.bytes", "algorithm": "sha256", "digest": blobDig}
		r, err = env.admitOp(t, execB, "C-notify", "p-sub-art", rev,
			map[string]any{"op": OpResultSubmit, "id": "R-art", "assignment": "AS-first", "candidate": cand},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("submit artifact candidate = (%+v, %v)", r, err)
		}
		rev = r.Revision

		// Principal waives O-prefs v2 for R-art
		r, err = env.admitOp(t, owner, "C-notify", "p-waive", rev,
			map[string]any{"op": OpObligationWaive, "id": "X-waive", "obligation": "O-prefs", "version": int64(2), "result": "R-art", "reason": "Verified manually"},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("waive = (%+v, %v)", r, err)
		}
		snap := env.snapshot(t)
		waiverRec, ok := snap.Projection.Record("X-waive")
		if !ok || waiverRec.Kind != "Waiver" {
			t.Fatalf("Waiver X-waive = (%+v, %v)", waiverRec, ok)
		}
		if waiverRec.Fields["reason"] != "Verified manually" || waiverRec.Fields["principal"] != owner.ActorID ||
			waiverRec.Fields["generation"] != int64(1) || waiverRec.Fields["result"] != "R-art" {
			t.Errorf("unexpected Waiver fields: %+v", waiverRec.Fields)
		}
		obRec, _ := snap.Projection.Record("O-prefs")
		if obRec.Fields["waiver"] != "X-waive" || obRec.Fields["version"] != int64(2) {
			t.Errorf("unexpected Obligation fields after waive: %+v", obRec.Fields)
		}
	})
}

// AC-2: A verdict binds exactly the tuple in evidence_bindings.
func TestAC2_VerdictBindsEvidenceBindings(t *testing.T) {
	defer guard(t)

	lc := testvectors.Lifecycle()
	p := readParity(t)

	t.Run("RunOpenFreezesExactLifecycleEvidenceBindings", func(t *testing.T) {
		defer guard(t)
		env := newWorkTestEnv(t)
		rev := env.activateCommitment(t)
		planner := env.roleBinding("planner", "planner:test", "C-notify", nil)
		owner := env.ownerBinding()

		eb0 := lc.EvidenceBindings[0]
		eb1 := lc.EvidenceBindings[1]

		r, err := env.admitOp(t, planner, "C-notify", "p-eb-setup", rev,
			map[string]any{"op": OpWorkCreate, "id": eb0["work"], "parent": "W-root", "title": "Retries"},
			map[string]any{"op": OpWorkAssign, "id": eb0["assignment"], "work": eb0["work"], "executor": eb0["producer"]},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("setup = (%+v, %v)", r, err)
		}
		rev = r.Revision

		r, err = env.admitOp(t, owner, "C-notify", "p-eb-ob", rev,
			map[string]any{
				"op":                 OpObligationSet,
				"id":                 eb0["obligation"],
				"work":               eb0["work"],
				"version":            eb0["criterion_version"],
				"title":              "Retry tests",
				"observer":           eb0["observer"],
				"verifier":           eb0["verifier"],
				"definition_sha256":  eb0["test_definition_sha256"],
				"environment_sha256": eb0["environment_sha256"],
			},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("obligation.set = (%+v, %v)", r, err)
		}
		rev = r.Revision

		asA := eb0["assignment"].(string)
		r, err = env.admitOp(t, env.roleBinding("executor", eb0["producer"].(string), "C-notify", &asA),
			"C-notify", "p-eb-sub0", rev,
			map[string]any{"op": OpResultSubmit, "id": eb0["result"], "assignment": eb0["assignment"], "candidate": eb0["candidate"]},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("submit gen 1 = (%+v, %v)", r, err)
		}
		rev = r.Revision

		r, err = env.admitOp(t, planner, "C-notify", "p-eb-run0", rev,
			map[string]any{"op": OpRunOpen, "id": eb0["run"], "obligation": eb0["obligation"], "result": eb0["result"]},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("run.open gen 1 = (%+v, %v)", r, err)
		}
		rev = r.Revision

		// Gen 2 on the same work
		r, err = env.admitOp(t, planner, "C-notify", "p-eb-as1", rev,
			map[string]any{"op": OpWorkAssign, "id": eb1["assignment"], "work": eb1["work"], "executor": eb1["producer"]},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("assign gen 2 = (%+v, %v)", r, err)
		}
		rev = r.Revision

		asB := eb1["assignment"].(string)
		r, err = env.admitOp(t, env.roleBinding("executor", eb1["producer"].(string), "C-notify", &asB),
			"C-notify", "p-eb-sub1", rev,
			map[string]any{"op": OpResultSubmit, "id": eb1["result"], "assignment": eb1["assignment"], "candidate": eb1["candidate"]},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("submit gen 2 = (%+v, %v)", r, err)
		}
		rev = r.Revision

		r, err = env.admitOp(t, planner, "C-notify", "p-eb-run1", rev,
			map[string]any{"op": OpRunOpen, "id": eb1["run"], "obligation": eb1["obligation"], "result": eb1["result"]},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("run.open gen 2 = (%+v, %v)", r, err)
		}

		snap := env.snapshot(t)
		for _, eb := range lc.EvidenceBindings {
			runRec, ok := snap.Projection.Record(eb["run"].(string))
			if !ok || runRec.Kind != "VerificationRun" {
				t.Fatalf("VerificationRun %v missing: %v", eb["run"], ok)
			}
			wantFields := map[string]any{
				"work":               eb["work"],
				"generation":         eb["generation"],
				"assignment":         eb["assignment"],
				"result":             eb["result"],
				"producer":           eb["producer"],
				"candidate":          eb["candidate"],
				"obligation":         eb["obligation"],
				"criterion_version":  eb["criterion_version"],
				"observer":           eb["observer"],
				"verifier":           eb["verifier"],
				"definition_sha256":  eb["test_definition_sha256"],
				"environment_sha256": eb["environment_sha256"],
			}
			if !reflect.DeepEqual(runRec.Fields, wantFields) {
				t.Errorf("VerificationRun %v fields = %+v, want %+v", eb["run"], runRec.Fields, wantFields)
			}
		}
	})

	t.Run("FullEvidenceBindingChainIncludingDelayedPass", func(t *testing.T) {
		defer guard(t)
		env := newWorkTestEnv(t)
		env.activateCommitment(t)

		for _, step := range p.LifecycleTrace {
			b := step.Binding.toGate(t)
			r, err := env.admit(t, b, step.Proposal)
			if err != nil || r.Disposition != "admitted" {
				t.Fatalf("step %s = (%+v, %v)", step.Name, r, err)
			}
		}

		snap := env.snapshot(t)
		for _, eb := range lc.EvidenceBindings {
			runRec, _ := snap.Projection.Record(eb["run"].(string))
			obsRec, ok := snap.Projection.Record(eb["observation"].(string))
			if !ok || obsRec.Kind != "Observation" {
				t.Fatalf("Observation %v missing", eb["observation"])
			}
			evRec, ok := snap.Projection.Record(eb["evidence"].(string))
			if !ok || evRec.Kind != "Evidence" {
				t.Fatalf("Evidence %v missing", eb["evidence"])
			}
			if runRec.Fields["work"] != eb["work"] ||
				runRec.Fields["generation"] != eb["generation"] ||
				runRec.Fields["assignment"] != eb["assignment"] ||
				runRec.Fields["result"] != eb["result"] ||
				runRec.Fields["producer"] != eb["producer"] ||
				!reflect.DeepEqual(runRec.Fields["candidate"], eb["candidate"]) ||
				runRec.Fields["obligation"] != eb["obligation"] ||
				runRec.Fields["criterion_version"] != eb["criterion_version"] ||
				runRec.Fields["observer"] != eb["observer"] ||
				runRec.Fields["verifier"] != eb["verifier"] ||
				obsRec.Fields["run"] != eb["run"] ||
				obsRec.Fields["observer"] != eb["observer"] ||
				evRec.Fields["run"] != eb["run"] ||
				evRec.Fields["observation"] != eb["observation"] ||
				evRec.Fields["verifier"] != eb["verifier"] ||
				evRec.Fields["verdict"] != eb["verdict"] {
				t.Errorf("tuple mismatch for %v: run=%+v obs=%+v ev=%+v", eb["evidence"], runRec.Fields, obsRec.Fields, evRec.Fields)
			}
		}
	})
}

// AC-3: A run whose observer or verifier is the result producer is rejected with forbidden.
func TestAC3_ProducerCannotObserveOrVerify(t *testing.T) {
	defer guard(t)

	p := readParity(t)
	lc := testvectors.Lifecycle()

	for _, tc := range []struct {
		name     string
		observer string
		verifier string
	}{
		{"ProducerIsObserver", "executor:alpha", "verifier:retry-tests"},
		{"ProducerIsVerifier", "observer:tests", "executor:alpha"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			env := newWorkTestEnv(t)
			rev := env.activateCommitment(t)
			planner := env.roleBinding("planner", "planner:test", "C-notify", nil)
			owner := env.ownerBinding()

			r, err := env.admitOp(t, planner, "C-notify", "p-setup", rev,
				map[string]any{"op": OpWorkCreate, "id": "W1", "parent": "W-root", "title": "Leaf"},
				map[string]any{"op": OpWorkAssign, "id": "AS-A", "work": "W1", "executor": "executor:alpha"},
			)
			if err != nil || r.Disposition != "admitted" {
				t.Fatalf("setup = (%+v, %v)", r, err)
			}
			rev = r.Revision

			r, err = env.admitOp(t, owner, "C-notify", "p-ob", rev,
				map[string]any{
					"op":                 OpObligationSet,
					"id":                 "O-retries",
					"work":               "W1",
					"version":            int64(1),
					"title":              "Check",
					"observer":           tc.observer,
					"verifier":           tc.verifier,
					"definition_sha256":  p.DefinitionSHA256,
					"environment_sha256": p.EnvironmentSHA256,
				},
			)
			if err != nil || r.Disposition != "admitted" {
				t.Fatalf("obligation.set = (%+v, %v)", r, err)
			}
			rev = r.Revision

			asA := "AS-A"
			r, err = env.admitOp(t, env.roleBinding("executor", "executor:alpha", "C-notify", &asA),
				"C-notify", "p-sub", rev,
				map[string]any{"op": OpResultSubmit, "id": "Result-A", "assignment": "AS-A", "candidate": lc.Subjects["A"]},
			)
			if err != nil || r.Disposition != "admitted" {
				t.Fatalf("result.submit = (%+v, %v)", r, err)
			}
			rev = r.Revision

			r, err = env.admitOp(t, planner, "C-notify", "p-run-self", rev,
				map[string]any{"op": OpRunOpen, "id": "V-self", "obligation": "O-retries", "result": "Result-A"},
			)
			if err != nil {
				t.Fatalf("Admit error: %v", err)
			}
			if r.Disposition != "rejected" || r.Code != "forbidden" {
				t.Errorf("run.open = (%s, %s), want (rejected, forbidden)", r.Disposition, r.Code)
			}
			snap := env.snapshot(t)
			if _, ok := snap.Projection.Record("V-self"); ok {
				t.Error("V-self must not be recorded on forbidden run.open")
			}
		})
	}
}

// AC-4: A witness byte field over 8 MiB fails Admit with unauthenticated and no receipt.
// A definition or environment whose SHA-256 differs from the run's gives a rejected
// witness_mismatch receipt. In both cases nothing is written to the artifact store.
func TestAC4_WitnessSizeAndDigestChecks(t *testing.T) {
	defer guard(t)

	p := readParity(t)
	lc := testvectors.Lifecycle()

	t.Run("ValidCandidateParity", func(t *testing.T) {
		defer guard(t)
		for _, tc := range p.CandidateCases {
			if got := gate.ValidCandidate(tc.Value); got != tc.Valid {
				t.Errorf("ValidCandidate(%s) = %v, want %v", tc.Name, got, tc.Valid)
			}
		}
	})

	t.Run("ProofOverMaxBytesFailsAuthenticateAndStoresNothing", func(t *testing.T) {
		defer guard(t)
		over := make([]byte, gate.MaxProofBytes+1)
		overDig := artifacts.Digest(over)

		for _, field := range []string{"definition", "environment", "artifact"} {
			t.Run("Witness_"+field, func(t *testing.T) {
				defer guard(t)
				env := newWorkTestEnv(t)
				rev := env.activateCommitment(t)
				runID := "V-A"
				obsB := env.roleBinding("observer", "observer:tests", "C-notify", &runID)
				w := &gate.Witness{
					Candidate:   lc.Subjects["A"].(map[string]any),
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
				setWitness(t, &obsB, w)

				_, err := env.admitOp(t, obsB, "C-notify", "p-over-"+field, rev,
					map[string]any{"op": OpObservationRecord, "id": "Obs-over", "run": "V-A"},
				)
				requireErrorCode(t, err, "unauthenticated")

				snap := env.snapshot(t)
				if snap.Revision != rev {
					t.Errorf("head revision changed from %d to %d on unauthenticated", rev, snap.Revision)
				}
				if has, err := env.artifacts.Has(overDig); err != nil || has {
					t.Errorf("artifact %s stored despite > MaxProofBytes", overDig)
				}
			})
		}

		for _, field := range []string{"definition", "environment"} {
			t.Run("Criterion_"+field, func(t *testing.T) {
				defer guard(t)
				env := newWorkTestEnv(t)
				rev := env.activateCommitment(t)
				obID := "O-over"
				verB := env.roleBinding("verifier", "verifier:test", "C-notify", &obID)
				c := &gate.Criterion{
					Work:        "W-root",
					Observer:    "observer:test",
					Definition:  []byte(p.DefinitionUTF8),
					Environment: []byte(p.EnvironmentUTF8),
				}
				if field == "definition" {
					c.Definition = over
				} else {
					c.Environment = over
				}
				setCriterion(t, &verB, c)

				_, err := env.admitOp(t, verB, "C-notify", "p-crit-over-"+field, rev,
					map[string]any{
						"op":                 OpObligationSet,
						"id":                 obID,
						"work":               "W-root",
						"version":            int64(1),
						"title":              "Over",
						"observer":           "observer:test",
						"verifier":           "verifier:test",
						"definition_sha256":  p.DefinitionSHA256,
						"environment_sha256": p.EnvironmentSHA256,
					},
				)
				requireErrorCode(t, err, "unauthenticated")
				if snap := env.snapshot(t); snap.Revision != rev {
					t.Errorf("head revision changed from %d to %d", rev, snap.Revision)
				}
				if has, err := env.artifacts.Has(overDig); err != nil || has {
					t.Errorf("criterion artifact stored despite > MaxProofBytes")
				}
			})
		}
	})

	t.Run("AuthenticateProofShapeRules", func(t *testing.T) {
		defer guard(t)
		env := newWorkTestEnv(t)
		rev := env.activateCommitment(t)
		runID := "V-A"

		// Witness on non-observer role -> unauthenticated
		badRole := env.roleBinding("verifier", "verifier:test", "C-notify", &runID)
		setWitness(t, &badRole, &gate.Witness{
			Candidate:   lc.Subjects["A"].(map[string]any),
			Definition:  []byte(p.DefinitionUTF8),
			Environment: []byte(p.EnvironmentUTF8),
			Artifact:    []byte(p.ReportUTF8),
		})
		_, err := env.admitOp(t, badRole, "C-notify", "p-bad-role-w", rev,
			map[string]any{"op": OpObservationRecord, "id": "Obs-x", "run": "V-A"},
		)
		requireErrorCode(t, err, "unauthenticated")

		// Criterion on non-verifier role -> unauthenticated
		badCritRole := env.roleBinding("observer", "observer:test", "C-notify", &runID)
		setCriterion(t, &badCritRole, &gate.Criterion{
			Work:        "W-root",
			Observer:    "observer:test",
			Definition:  []byte(p.DefinitionUTF8),
			Environment: []byte(p.EnvironmentUTF8),
		})
		_, err = env.admitOp(t, badCritRole, "C-notify", "p-bad-role-c", rev,
			map[string]any{"op": OpObservationRecord, "id": "Obs-y", "run": "V-A"},
		)
		requireErrorCode(t, err, "unauthenticated")

		// Invalid Witness.Candidate -> unauthenticated
		badCand := env.roleBinding("observer", "observer:test", "C-notify", &runID)
		setWitness(t, &badCand, &gate.Witness{
			Candidate:   map[string]any{"kind": "git.commit", "algorithm": "sha1", "digest": "bad"},
			Definition:  []byte(p.DefinitionUTF8),
			Environment: []byte(p.EnvironmentUTF8),
			Artifact:    []byte(p.ReportUTF8),
		})
		_, err = env.admitOp(t, badCand, "C-notify", "p-bad-cand", rev,
			map[string]any{"op": OpObservationRecord, "id": "Obs-z", "run": "V-A"},
		)
		requireErrorCode(t, err, "unauthenticated")

		// Invalid Criterion.Work -> unauthenticated
		badCritWork := env.roleBinding("verifier", "verifier:test", "C-notify", &runID)
		setCriterion(t, &badCritWork, &gate.Criterion{
			Work:        "1-bad",
			Observer:    "observer:test",
			Definition:  []byte(p.DefinitionUTF8),
			Environment: []byte(p.EnvironmentUTF8),
		})
		_, err = env.admitOp(t, badCritWork, "C-notify", "p-bad-work", rev,
			map[string]any{"op": OpObservationRecord, "id": "Obs-w", "run": "V-A"},
		)
		requireErrorCode(t, err, "unauthenticated")
	})

	t.Run("DigestMismatchRejectsWitnessMismatchAndStoresNothing", func(t *testing.T) {
		defer guard(t)
		for _, mismatch := range []string{"definition", "environment", "candidate"} {
			t.Run(mismatch, func(t *testing.T) {
				defer guard(t)
				env := newWorkTestEnv(t)
				rev := env.activateCommitment(t)
				planner := env.roleBinding("planner", "planner:test", "C-notify", nil)
				owner := env.ownerBinding()

				r, err := env.admitOp(t, planner, "C-notify", "p-s1", rev,
					map[string]any{"op": OpWorkCreate, "id": "W1", "parent": "W-root", "title": "Leaf"},
					map[string]any{"op": OpWorkAssign, "id": "AS-A", "work": "W1", "executor": "executor:alpha"},
				)
				if err != nil || r.Disposition != "admitted" {
					t.Fatalf("setup1 = (%+v, %v)", r, err)
				}
				rev = r.Revision

				r, err = env.admitOp(t, owner, "C-notify", "p-s2", rev,
					map[string]any{
						"op":                 OpObligationSet,
						"id":                 "O-retries",
						"work":               "W1",
						"version":            int64(1),
						"title":              "Check",
						"observer":           "observer:tests",
						"verifier":           "verifier:retry-tests",
						"definition_sha256":  p.DefinitionSHA256,
						"environment_sha256": p.EnvironmentSHA256,
					},
				)
				if err != nil || r.Disposition != "admitted" {
					t.Fatalf("setup2 = (%+v, %v)", r, err)
				}
				rev = r.Revision

				asA := "AS-A"
				r, err = env.admitOp(t, env.roleBinding("executor", "executor:alpha", "C-notify", &asA),
					"C-notify", "p-s3", rev,
					map[string]any{"op": OpResultSubmit, "id": "Result-A", "assignment": "AS-A", "candidate": lc.Subjects["A"]},
				)
				if err != nil || r.Disposition != "admitted" {
					t.Fatalf("setup3 = (%+v, %v)", r, err)
				}
				rev = r.Revision

				r, err = env.admitOp(t, planner, "C-notify", "p-s4", rev,
					map[string]any{"op": OpRunOpen, "id": "V-A", "obligation": "O-retries", "result": "Result-A"},
				)
				if err != nil || r.Disposition != "admitted" {
					t.Fatalf("setup4 = (%+v, %v)", r, err)
				}
				rev = r.Revision

				uniqueReport := []byte("unique-report-" + mismatch)
				uniqueDef := []byte("wrong-def-" + mismatch)
				uniqueEnv := []byte("wrong-env-" + mismatch)

				w := &gate.Witness{
					Candidate:   lc.Subjects["A"].(map[string]any),
					Definition:  []byte(p.DefinitionUTF8),
					Environment: []byte(p.EnvironmentUTF8),
					Artifact:    uniqueReport,
				}
				switch mismatch {
				case "definition":
					w.Definition = uniqueDef
				case "environment":
					w.Environment = uniqueEnv
				case "candidate":
					w.Candidate = lc.Subjects["B"].(map[string]any)
				}

				runID := "V-A"
				obsB := env.roleBinding("observer", "observer:tests", "C-notify", &runID)
				setWitness(t, &obsB, w)

				r, err = env.admitOp(t, obsB, "C-notify", "p-obs-mismatch", rev,
					map[string]any{"op": OpObservationRecord, "id": "Obs-bad", "run": "V-A"},
				)
				if err != nil {
					t.Fatalf("Admit error: %v", err)
				}
				if r.Disposition != "rejected" || r.Code != "witness_mismatch" {
					t.Errorf("observation.record = (%s, %s), want (rejected, witness_mismatch)", r.Disposition, r.Code)
				}

				// Nothing (definition, environment, or artifact) may be written to the artifact store.
				for _, blob := range [][]byte{w.Definition, w.Environment, w.Artifact} {
					dig := artifacts.Digest(blob)
					if has, err := env.artifacts.Has(dig); err != nil || has {
						t.Errorf("artifact %s was written on rejected witness_mismatch", dig)
					}
				}
				if _, ok := env.snapshot(t).Projection.Record("Obs-bad"); ok {
					t.Error("Obs-bad must not be recorded on witness_mismatch")
				}
			})
		}
	})

	t.Run("EvidenceRecordVerifiesStoredArtifacts", func(t *testing.T) {
		defer guard(t)
		env := newWorkTestEnv(t)
		env.activateCommitment(t)

		// Play up to observe_Obs_A in lifecycle trace
		var lastObsStep parityLifecycleStep
		for _, step := range p.LifecycleTrace {
			b := step.Binding.toGate(t)
			r, err := env.admit(t, b, step.Proposal)
			if err != nil || r.Disposition != "admitted" {
				t.Fatalf("step %s = (%+v, %v)", step.Name, r, err)
			}
			if step.Name == "observe_Obs_A" {
				lastObsStep = step
				break
			}
		}

		// Corrupt the report artifact on disk before evidence.record
		corruptPath := filepath.Join(env.artDir, p.ReportSHA256[:2], p.ReportSHA256)
		if err := os.WriteFile(corruptPath, []byte("corrupted"), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		rev := lastObsStep.ExpectedReceipt.Revision
		runID := "V-A"
		verB := env.roleBinding("verifier", "verifier:retry-tests", "C-notify", &runID)
		_, err := env.admitOp(t, verB, "C-notify", "p-ev-corrupt", rev,
			map[string]any{"op": OpEvidenceRecord, "id": "E-corrupt", "run": "V-A", "observation": "Obs-A", "verdict": "pass"},
		)
		requireErrorCode(t, err, "integrity_error")
		if _, ok := env.snapshot(t).Projection.Record("E-corrupt"); ok {
			t.Error("E-corrupt must not be recorded when artifact verification fails")
		}
	})
}

// AC-5: Reassignment advances the generation and clears the previous result and candidate.
func TestAC5_ReassignmentAdvancesGenerationAndClearsResult(t *testing.T) {
	defer guard(t)

	lc := testvectors.Lifecycle()
	env := newWorkTestEnv(t)
	rev := env.activateCommitment(t)
	planner := env.roleBinding("planner", "planner:test", "C-notify", nil)

	r, err := env.admitOp(t, planner, "C-notify", "p-a1", rev,
		map[string]any{"op": OpWorkCreate, "id": "W1", "parent": "W-root", "title": "Work"},
		map[string]any{"op": OpWorkAssign, "id": "AS-A", "work": "W1", "executor": "executor:alpha"},
	)
	if err != nil || r.Disposition != "admitted" {
		t.Fatalf("create+assign1 = (%+v, %v)", r, err)
	}
	rev = r.Revision

	asA := "AS-A"
	alpha := env.roleBinding("executor", "executor:alpha", "C-notify", &asA)
	r, err = env.admitOp(t, alpha, "C-notify", "p-sub1", rev,
		map[string]any{"op": OpResultSubmit, "id": "Result-A", "assignment": "AS-A", "candidate": lc.Subjects["A"]},
	)
	if err != nil || r.Disposition != "admitted" {
		t.Fatalf("submit1 = (%+v, %v)", r, err)
	}
	rev = r.Revision

	// Reassign to AS-B
	r, err = env.admitOp(t, planner, "C-notify", "p-a2", rev,
		map[string]any{"op": OpWorkAssign, "id": "AS-B", "work": "W1", "executor": "executor:beta"},
	)
	if err != nil || r.Disposition != "admitted" {
		t.Fatalf("reassign = (%+v, %v)", r, err)
	}
	rev = r.Revision

	snap := env.snapshot(t)
	wRec, _ := snap.Projection.Record("W1")
	if wRec.Fields["generation"] != int64(2) ||
		wRec.Fields["assignment"] != "AS-B" ||
		wRec.Fields["state"] != "assigned" ||
		wRec.Fields["candidate"] != nil ||
		wRec.Fields["result"] != nil {
		t.Errorf("WorkItem W1 after reassignment = %+v", wRec.Fields)
	}
	asARec, _ := snap.Projection.Record("AS-A")
	if asARec.Fields["state"] != "superseded" {
		t.Errorf("AS-A state = %v, want superseded", asARec.Fields["state"])
	}
	asBRec, _ := snap.Projection.Record("AS-B")
	if asBRec.Fields["state"] != "current" || asBRec.Fields["generation"] != int64(2) {
		t.Errorf("AS-B fields = %+v, want current gen 2", asBRec.Fields)
	}

	// Submitting a result on the stale assignment AS-A must be rejected.
	r, err = env.admitOp(t, alpha, "C-notify", "p-stale-sub", rev,
		map[string]any{"op": OpResultSubmit, "id": "Result-late", "assignment": "AS-A", "candidate": lc.Subjects["A"]},
	)
	if err != nil {
		t.Fatalf("stale submit error: %v", err)
	}
	if r.Disposition != "rejected" || r.Code != "forbidden" {
		t.Errorf("stale submit = (%s, %s), want (rejected, forbidden)", r.Disposition, r.Code)
	}
	if _, ok := env.snapshot(t).Projection.Record("Result-late"); ok {
		t.Error("Result-late must not be recorded on stale assignment")
	}
}

// AC-6: work.spec stores a valid spec and rejects an invalid one with invalid_op.
func TestAC6_WorkSpec(t *testing.T) {
	defer guard(t)

	validSpec := map[string]any{
		"kind":       "function",
		"implements": "billing.ApplyCredit@v1",
		"tier":       "implementer",
		"scope": map[string]any{
			"write": []any{"internal/billing/credit.go"},
			"read":  []any{},
		},
		"reuse": []any{},
		"tests": []any{"O-a"},
		"budget": map[string]any{
			"diff_lines": int64(120),
			"files":      int64(2),
			"attempts":   int64(3),
		},
	}

	cloneSpec := func() map[string]any {
		raw, err := codec.Encode(validSpec)
		if err != nil {
			t.Fatalf("Encode validSpec: %v", err)
		}
		m, err := codec.DecodeObject(raw)
		if err != nil {
			t.Fatalf("DecodeObject validSpec: %v", err)
		}
		return m
	}

	t.Run("ValidSpecAdmittedAndStored", func(t *testing.T) {
		defer guard(t)
		env := newWorkTestEnv(t)
		rev := env.activateCommitment(t)
		planner := env.roleBinding("planner", "planner:test", "C-notify", nil)
		owner := env.ownerBinding()

		r, err := env.admitOp(t, planner, "C-notify", "p-ws-create", rev,
			map[string]any{"op": OpWorkCreate, "id": "W-a", "parent": "W-root", "title": "ApplyCredit"},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("create W-a = (%+v, %v)", r, err)
		}
		rev = r.Revision

		// Admitted by planner
		r, err = env.admitOp(t, planner, "C-notify", "p-ws-1", rev,
			map[string]any{"op": OpWorkSpec, "id": "W-a", "spec": cloneSpec()},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("work.spec planner = (%+v, %v)", r, err)
		}
		rev = r.Revision

		snap := env.snapshot(t)
		wRec, ok := snap.Projection.Record("W-a")
		if !ok {
			t.Fatal("W-a missing")
		}
		if !reflect.DeepEqual(wRec.Fields["spec"], validSpec) {
			t.Errorf("W-a.fields.spec = %+v, want %+v", wRec.Fields["spec"], validSpec)
		}

		// Verify emitted WorkSpecSet event shape: v1, {id, spec}
		evs, err := env.store.Events(rev-1, rev-1)
		if err != nil || len(evs) != 1 {
			t.Fatalf("Events: %+v, %v", evs, err)
		}
		if evs[0].Type != "WorkSpecSet" || evs[0].EventVersion != 1 ||
			!reflect.DeepEqual(evs[0].Data, map[string]any{"id": "W-a", "spec": validSpec}) {
			t.Errorf("WorkSpecSet event = %+v", evs[0])
		}

		// Admitted by principal with implements: null and zero budgets
		specNull := cloneSpec()
		specNull["kind"] = "spike"
		specNull["implements"] = nil
		specNull["tier"] = "architect"
		specNull["budget"] = map[string]any{"diff_lines": int64(0), "files": int64(0), "attempts": int64(0)}
		r, err = env.admitOp(t, owner, "C-notify", "p-ws-2", rev,
			map[string]any{"op": OpWorkSpec, "id": "W-a", "spec": specNull},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("work.spec principal = (%+v, %v)", r, err)
		}
		gotSnap := env.snapshot(t)
		rec, _ := gotSnap.Projection.Record("W-a")
		if !reflect.DeepEqual(rec.Fields["spec"], specNull) {
			t.Errorf("updated spec = %+v, want %+v", rec.Fields["spec"], specNull)
		}
	})

	t.Run("InvalidSpecsRejectedWithInvalidOp", func(t *testing.T) {
		defer guard(t)
		env := newWorkTestEnv(t)
		rev := env.activateCommitment(t)
		planner := env.roleBinding("planner", "planner:test", "C-notify", nil)

		r, err := env.admitOp(t, planner, "C-notify", "p-ws-c", rev,
			map[string]any{"op": OpWorkCreate, "id": "W-a", "parent": "W-root", "title": "ApplyCredit"},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("create W-a = (%+v, %v)", r, err)
		}
		rev = r.Revision

		makeMut := func(fn func(map[string]any)) map[string]any {
			m := cloneSpec()
			fn(m)
			return m
		}

		badSpecs := []struct {
			name string
			spec any
		}{
			{"contract_invalid_kind_lambda", map[string]any{"kind": "lambda"}},
			{"spec_not_object", "not-an-object"},
			{"unknown_kind", makeMut(func(m map[string]any) { m["kind"] = "lambda" })},
			{"unknown_tier", makeMut(func(m map[string]any) { m["tier"] = "intern" })},
			{"missing_budget", makeMut(func(m map[string]any) { delete(m, "budget") })},
			{"missing_implements", makeMut(func(m map[string]any) { delete(m, "implements") })},
			{"extra_field_spec", makeMut(func(m map[string]any) { m["extra"] = true })},
			{"implements_no_version", makeMut(func(m map[string]any) { m["implements"] = "billing.ApplyCredit" })},
			{"implements_no_v_prefix", makeMut(func(m map[string]any) { m["implements"] = "billing.ApplyCredit@1" })},
			{"implements_bad_start", makeMut(func(m map[string]any) { m["implements"] = "1bad@v1" })},
			{"scope_extra_field", makeMut(func(m map[string]any) { m["scope"].(map[string]any)["extra"] = []any{} })},
			{"scope_missing_read", makeMut(func(m map[string]any) { delete(m["scope"].(map[string]any), "read") })},
			{"scope_empty_glob", makeMut(func(m map[string]any) { m["scope"].(map[string]any)["write"] = []any{""} })},
			{"reuse_empty_symbol", makeMut(func(m map[string]any) { m["reuse"] = []any{""} })},
			{"tests_invalid_id", makeMut(func(m map[string]any) { m["tests"] = []any{"1bad"} })},
			{"budget_extra_field", makeMut(func(m map[string]any) { m["budget"].(map[string]any)["extra"] = int64(1) })},
			{"budget_missing_files", makeMut(func(m map[string]any) { delete(m["budget"].(map[string]any), "files") })},
			{"budget_negative_diff", makeMut(func(m map[string]any) { m["budget"].(map[string]any)["diff_lines"] = int64(-1) })},
			{"budget_negative_files", makeMut(func(m map[string]any) { m["budget"].(map[string]any)["files"] = int64(-1) })},
			{"budget_negative_attempts", makeMut(func(m map[string]any) { m["budget"].(map[string]any)["attempts"] = int64(-1) })},
			{"budget_non_int", makeMut(func(m map[string]any) { m["budget"].(map[string]any)["files"] = "2" })},
		}

		for i, tc := range badSpecs {
			r, err := env.admitOp(t, planner, "C-notify", "p-ws-bad-"+string(rune('a'+i)), rev,
				map[string]any{"op": OpWorkSpec, "id": "W-a", "spec": tc.spec},
			)
			if err != nil {
				t.Fatalf("%s Admit error: %v", tc.name, err)
			}
			rev = r.Revision
			if r.Disposition != "rejected" || r.Code != "invalid_op" {
				t.Errorf("%s = (%s, %s), want (rejected, invalid_op)", tc.name, r.Disposition, r.Code)
			}
		}

		// Extra op field rejected with invalid_op
		r, err = env.admitOp(t, planner, "C-notify", "p-ws-op-extra", rev,
			map[string]any{"op": OpWorkSpec, "id": "W-a", "spec": cloneSpec(), "extra": int64(1)},
		)
		if err != nil {
			t.Fatalf("op extra error: %v", err)
		}
		if r.Disposition != "rejected" || r.Code != "invalid_op" {
			t.Errorf("op extra = (%s, %s), want (rejected, invalid_op)", r.Disposition, r.Code)
		}
	})

	t.Run("RoleNotFoundAndClosedWork", func(t *testing.T) {
		defer guard(t)
		env := newWorkTestEnv(t)
		rev := env.activateCommitment(t)
		planner := env.roleBinding("planner", "planner:test", "C-notify", nil)

		r, err := env.admitOp(t, planner, "C-notify", "p-ws-setup", rev,
			map[string]any{"op": OpWorkCreate, "id": "W-a", "parent": "W-root", "title": "ApplyCredit"},
			map[string]any{"op": OpWorkAssign, "id": "AS-a", "work": "W-a", "executor": "executor:test"},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("setup = (%+v, %v)", r, err)
		}
		rev = r.Revision

		// Executor cannot call work.spec -> forbidden
		asA := "AS-a"
		execB := env.roleBinding("executor", "executor:test", "C-notify", &asA)
		r, err = env.admitOp(t, execB, "C-notify", "p-ws-forbid", rev,
			map[string]any{"op": OpWorkSpec, "id": "W-a", "spec": cloneSpec()},
		)
		if err != nil {
			t.Fatalf("executor work.spec error: %v", err)
		}
		rev = r.Revision
		if r.Disposition != "rejected" || r.Code != "forbidden" {
			t.Errorf("executor work.spec = (%s, %s), want (rejected, forbidden)", r.Disposition, r.Code)
		}

		// Missing work -> not_found
		r, err = env.admitOp(t, planner, "C-notify", "p-ws-nf", rev,
			map[string]any{"op": OpWorkSpec, "id": "W-missing", "spec": cloneSpec()},
		)
		if err != nil {
			t.Fatalf("missing work.spec error: %v", err)
		}
		if r.Disposition != "rejected" || r.Code != "not_found" {
			t.Errorf("missing work.spec = (%s, %s), want (rejected, not_found)", r.Disposition, r.Code)
		}

		// Closed work -> invalid_transition (mark W-a closed via WorkClosed event since work.close is P1-05)
		snap, _, err := env.store.Transact("test", "p-close-wa", func() (t time.Time) { return env.clockTime },
			func(_ store.Snapshot, _ time.Time) ([]codec.EventSpec, error) {
				return []codec.EventSpec{{
					Type:         "WorkClosed",
					EventVersion: 1,
					Data:         map[string]any{"id": "W-a", "outcome": strings.Repeat("a", 64)},
				}}, nil
			},
		)
		if err != nil {
			t.Fatalf("Transact(WorkClosed): %v", err)
		}
		rev = snap.Revision

		r, err = env.admitOp(t, planner, "C-notify", "p-ws-closed", rev,
			map[string]any{"op": OpWorkSpec, "id": "W-a", "spec": cloneSpec()},
		)
		if err != nil {
			t.Fatalf("closed work.spec error: %v", err)
		}
		if r.Disposition != "rejected" || r.Code != "invalid_transition" {
			t.Errorf("closed work.spec = (%s, %s), want (rejected, invalid_transition)", r.Disposition, r.Code)
		}
	})
}

// AC-8: Folding each golden log from tests/test_work.py through the registered reducers
// reproduces every recorded snapshot.
func TestAC8_GoldenWorkReplay(t *testing.T) {
	defer guard(t)

	p := readParity(t)

	t.Run("AllWorkEventsRegistered", func(t *testing.T) {
		defer guard(t)
		env := newWorkTestEnv(t)
		expectedEvents := []string{
			"WorkCreated", "CoverageSet", "WorkAssigned", "ResultSubmitted",
			"ObligationSet", "RunOpened", "ObservationRecorded", "EvidenceRecorded",
			"ObligationWaived", "WorkAccepted", "WorkClosed", "WorkReopened",
			"CommitmentSatisfied", "CommitmentReopened", "WorkSpecSet",
		}
		for _, ev := range expectedEvents {
			if !env.reg.Known(ev, 1) {
				t.Errorf("registry missing (%s, v1)", ev)
			}
		}
	})

	t.Run("GoldenTestWorkScenarios", func(t *testing.T) {
		defer guard(t)
		var workNames []string
		for _, name := range testvectors.GoldenNames() {
			if strings.HasPrefix(name, "test_work.") {
				workNames = append(workNames, name)
			}
		}
		if len(workNames) != 8 {
			t.Fatalf("found %d test_work golden scenarios, want 8: %v", len(workNames), workNames)
		}

		for _, name := range workNames {
			t.Run(name, func(t *testing.T) {
				defer guard(t)
				env := newWorkTestEnv(t)
				sc := testvectors.Golden(name)

				proj := projection.Empty()
				snapIdx := 0
				for _, gev := range sc.Events {
					ev := codec.Event{
						V:            gev.V,
						EventVersion: gev.EventVersion,
						Revision:     gev.Revision,
						BatchStart:   gev.BatchStart,
						BatchSize:    gev.BatchSize,
						ActorID:      gev.ActorID,
						ProposalID:   gev.ProposalID,
						At:           gev.At,
						Type:         gev.Type,
						Data:         gev.Data,
						PrevHash:     gev.PrevHash,
						Hash:         gev.Hash,
					}
					next, _, err := env.reg.Apply(proj, ev)
					if err != nil {
						t.Fatalf("Apply rev %d (%s): %v", gev.Revision, gev.Type, err)
					}
					proj = next

					if gev.Revision == gev.BatchStart+gev.BatchSize-1 {
						if snapIdx >= len(sc.Snapshots) {
							t.Fatalf("more batches than snapshots at rev %d", gev.Revision)
						}
						wantSnap := sc.Snapshots[snapIdx]
						snapIdx++
						if wantSnap.Revision != gev.Revision {
							t.Fatalf("snapshot revision = %d, want %d", wantSnap.Revision, gev.Revision)
						}
						gotSum, err := proj.Checksum()
						if err != nil {
							t.Fatalf("proj.Checksum rev %d: %v", gev.Revision, err)
						}
						if gotSum != wantSnap.ProjectionChecksum {
							t.Errorf("rev %d checksum = %s, want %s", gev.Revision, gotSum, wantSnap.ProjectionChecksum)
						}
						if !reflect.DeepEqual(proj.Map(), wantSnap.Projection) {
							t.Errorf("rev %d projection mismatch:\ngot  %v\nwant %v", gev.Revision, proj.Map(), wantSnap.Projection)
						}
					}
				}
				if snapIdx != len(sc.Snapshots) {
					t.Errorf("checked %d snapshots, want %d", snapIdx, len(sc.Snapshots))
				}
			})
		}
	})

	t.Run("NegativeEventValidation", func(t *testing.T) {
		defer guard(t)
		env := newWorkTestEnv(t)
		baseProj, err := projection.FromMap(p.NegativeEvents.BaseProjection)
		if err != nil {
			t.Fatalf("projection.FromMap: %v", err)
		}
		for _, tc := range p.NegativeEvents.Cases {
			t.Run(tc.Name, func(t *testing.T) {
				defer guard(t)
				_, _, err := env.reg.Apply(baseProj, codec.Event{
					V:            1,
					EventVersion: 1,
					Revision:     99,
					BatchStart:   99,
					BatchSize:    1,
					Type:         tc.Type,
					Data:         tc.Data,
				})
				requireErrorCode(t, err, tc.ExpectedError)
			})
		}
	})
}

// AC-9: Redelivery re-checks prior access with the redelivering binding.
func TestAC9_RedeliveryPriorAccess(t *testing.T) {
	defer guard(t)

	t.Run("ExecutorRedeliveryChecksBindingAtReceiptRevision", func(t *testing.T) {
		defer guard(t)
		env := newWorkTestEnv(t)
		rev := env.activateCommitment(t)
		planner := env.roleBinding("planner", "planner:test", "C-notify", nil)

		r, err := env.admitOp(t, planner, "C-notify", "p-setup", rev,
			map[string]any{"op": OpWorkCreate, "id": "W2", "parent": "W-root", "title": "Sibling"},
			map[string]any{"op": OpWorkAssign, "id": "AS-root", "work": "W-root", "executor": "executor:test"},
			map[string]any{"op": OpWorkAssign, "id": "AS-sibling", "work": "W2", "executor": "executor:test"},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("setup = (%+v, %v)", r, err)
		}
		rev = r.Revision

		createProp := map[string]any{
			"v":             int64(1),
			"proposal_id":   "p-private-create",
			"commitment":    "C-notify",
			"base_revision": rev,
			"ops":           []any{map[string]any{"op": OpWorkCreate, "id": "W-allowed", "parent": "W-root", "title": "Child"}},
			"justification": []any{},
		}
		asRoot := "AS-root"
		binding := env.roleBinding("executor", "executor:test", "C-notify", &asRoot)
		accepted := env.admitMust(t, binding, createProp)
		rev = accepted.Revision

		// Reassign W-root to another executor after accepted was recorded.
		r, err = env.admitOp(t, planner, "C-notify", "p-reassign", rev,
			map[string]any{"op": OpWorkAssign, "id": "AS-new", "work": "W-root", "executor": "executor:another"},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("reassign = (%+v, %v)", r, err)
		}
		headBefore := r.Revision

		// Original binding still had prior access at accepted.Revision -> returns receipt, appends nothing.
		redeliv, err := env.admit(t, binding, createProp)
		if err != nil {
			t.Fatalf("original binding redelivery: %v", err)
		}
		if !reflect.DeepEqual(redeliv, accepted) {
			t.Errorf("redelivery = %+v, want %+v", redeliv, accepted)
		}
		if got := env.snapshot(t).Revision; got != headBefore {
			t.Errorf("head revision = %d, want %d", got, headBefore)
		}

		// Same actor_id with sibling assignment (not assigned to W-root at accepted.Revision) -> unauthenticated.
		asSibling := "AS-sibling"
		otherBinding := env.roleBinding("executor", "executor:test", "C-notify", &asSibling)
		_, err = env.admit(t, otherBinding, createProp)
		requireErrorCode(t, err, "unauthenticated")
		if got := env.snapshot(t).Revision; got != headBefore {
			t.Errorf("head revision changed on unauthenticated redelivery: %d != %d", got, headBefore)
		}
	})

	t.Run("SkipCodesSkipPriorAccessAndNonSkipCodesEnforceIt", func(t *testing.T) {
		defer guard(t)
		env := newWorkTestEnv(t)
		rev := env.activateCommitment(t)
		planner := env.roleBinding("planner", "planner:test", "C-notify", nil)

		r, err := env.admitOp(t, planner, "C-notify", "p-skip-setup", rev,
			map[string]any{"op": OpWorkCreate, "id": "W1", "parent": "W-root", "title": "Child"},
			map[string]any{"op": OpWorkAssign, "id": "AS-root", "work": "W-root", "executor": "executor:test"},
			map[string]any{"op": OpWorkAssign, "id": "AS-w1", "work": "W1", "executor": "executor:test"},
		)
		if err != nil || r.Disposition != "admitted" {
			t.Fatalf("setup = (%+v, %v)", r, err)
		}
		rev = r.Revision

		asRoot := "AS-root"
		asW1 := "AS-w1"
		bRoot := env.roleBinding("executor", "executor:test", "C-notify", &asRoot)
		bW1 := env.roleBinding("executor", "executor:test", "C-notify", &asW1)

		skipCases := []struct {
			name     string
			wantCode string
			prop     map[string]any
		}{
			{
				"bad_revision", "bad_revision",
				map[string]any{
					"v": int64(1), "proposal_id": "p-skip-badrev", "commitment": "C-notify", "base_revision": rev + 99,
					"ops": []any{map[string]any{"op": OpWorkCreate, "id": "W-s1", "parent": "W-root", "title": "t"}}, "justification": []any{},
				},
			},
			{
				"invalid_op", "invalid_op",
				map[string]any{
					"v": int64(1), "proposal_id": "p-skip-invop", "commitment": "C-notify", "base_revision": rev,
					"ops": []any{map[string]any{"op": OpWorkCreate, "id": "W-s2", "parent": "W-root"}}, "justification": []any{},
				},
			},
			{
				"unknown_op", "unknown_op",
				map[string]any{
					"v": int64(1), "proposal_id": "p-skip-unk", "commitment": "C-notify", "base_revision": rev,
					"ops": []any{map[string]any{"op": "work.nonexistent", "id": "W-s3"}}, "justification": []any{},
				},
			},
			{
				"forbidden", "forbidden",
				map[string]any{
					"v": int64(1), "proposal_id": "p-skip-forb", "commitment": "C-notify", "base_revision": rev,
					"ops": []any{map[string]any{"op": OpWorkCreate, "id": "W-s4", "parent": "W1", "title": "t"}}, "justification": []any{},
				},
			},
			{
				"not_found", "not_found",
				map[string]any{
					"v": int64(1), "proposal_id": "p-skip-nf", "commitment": "C-notify", "base_revision": rev,
					"ops": []any{map[string]any{"op": OpWorkAssign, "id": "AS-nf", "work": "W-missing", "executor": "executor:test"}}, "justification": []any{},
				},
			},
		}

		for _, tc := range skipCases {
			var firstB gate.Binding
			var otherB gate.Binding
			if tc.wantCode == "not_found" {
				firstB = planner
				otherB = env.roleBinding("executor", "planner:test", "C-notify", &asW1)
			} else {
				firstB = bRoot
				otherB = bW1
			}
			rec, err := env.admit(t, firstB, tc.prop)
			if err != nil {
				t.Fatalf("%s Admit: %v", tc.name, err)
			}
			if rec.Disposition != "rejected" || rec.Code != tc.wantCode {
				t.Fatalf("%s = (%s, %s), want (rejected, %s)", tc.name, rec.Disposition, rec.Code, tc.wantCode)
			}
			rev = rec.Revision

			// Redelivery with different binding skips PriorAccess for these 5 codes.
			redeliv, err := env.admit(t, otherB, tc.prop)
			if err != nil {
				t.Fatalf("%s redelivery failed (expected skip): %v", tc.name, err)
			}
			if !reflect.DeepEqual(redeliv, rec) {
				t.Errorf("%s redelivery = %+v, want %+v", tc.name, redeliv, rec)
			}
		}

		// A receipt with id_exists (not in the 5 skip codes) MUST run PriorAccess on redelivery.
		idExistsProp := map[string]any{
			"v": int64(1), "proposal_id": "p-noskip-idexists", "commitment": "C-notify", "base_revision": rev,
			"ops": []any{map[string]any{"op": OpWorkCreate, "id": "W1", "parent": "W-root", "title": "dup"}}, "justification": []any{},
		}
		rec, err := env.admit(t, bRoot, idExistsProp)
		if err != nil || rec.Code != "id_exists" {
			t.Fatalf("id_exists = (%+v, %v)", rec, err)
		}
		_, err = env.admit(t, bW1, idExistsProp)
		requireErrorCode(t, err, "unauthenticated")
	})
}

func TestNegative_WorkOpsParity(t *testing.T) {
	defer guard(t)

	p := readParity(t)
	for _, tc := range p.NegativeOps {
		t.Run(tc.Name, func(t *testing.T) {
			defer guard(t)
			env := newWorkTestEnv(t)
			rev := env.activateCommitment(t)
			planner := env.roleBinding("planner", "planner:test", "C-notify", nil)
			owner := env.ownerBinding()
			lc := testvectors.Lifecycle()

			// Replay the exact setup used by gen_work_parity.py
			setupOps := []struct {
				b    gate.Binding
				op   map[string]any
				comm string
			}{
				{planner, map[string]any{"op": OpWorkCreate, "id": "W1", "parent": "W-root", "title": "Leaf 1"}, "C-notify"},
				{planner, map[string]any{"op": OpWorkCreate, "id": "W2", "parent": "W-root", "title": "Leaf 2"}, "C-notify"},
				{owner, map[string]any{"op": OpObligationSet, "id": "O-1", "work": "W1", "version": int64(1), "title": "Check", "observer": "observer:test", "verifier": "verifier:test", "definition_sha256": p.DefinitionSHA256, "environment_sha256": p.EnvironmentSHA256}, "C-notify"},
				{planner, map[string]any{"op": OpWorkAssign, "id": "AS-1", "work": "W1", "executor": "executor:test"}, "C-notify"},
				{env.roleBinding("executor", "executor:test", "C-notify", strPtr("AS-1")), map[string]any{"op": OpResultSubmit, "id": "R-1", "assignment": "AS-1", "candidate": lc.Subjects["A"]}, "C-notify"},
				{planner, map[string]any{"op": OpRunOpen, "id": "V-1", "obligation": "O-1", "result": "R-1"}, "C-notify"},
				{obsBinding(t, env, "observer:test", "C-notify", "V-1", lc.Subjects["A"].(map[string]any), p), map[string]any{"op": OpObservationRecord, "id": "Obs-1", "run": "V-1"}, "C-notify"},
				{planner, map[string]any{"op": OpWorkAssign, "id": "AS-2", "work": "W2", "executor": "executor:two"}, "C-notify"},
				{env.roleBinding("executor", "executor:two", "C-notify", strPtr("AS-2")), map[string]any{"op": OpResultSubmit, "id": "R-2", "assignment": "AS-2", "candidate": lc.Subjects["B"]}, "C-notify"},
			}
			for i, s := range setupOps {
				r := env.admitMust(t, s.b, map[string]any{
					"v": int64(1), "proposal_id": "p-setup-" + string(rune('a'+i)), "commitment": s.comm,
					"base_revision": rev, "ops": []any{s.op}, "justification": []any{},
				})
				rev = r.Revision
			}
			// Proposed C-other
			r := env.admitMust(t, owner, map[string]any{
				"v": int64(1), "proposal_id": "p-other-c", "commitment": "C-other",
				"base_revision": int64(0), "ops": []any{map[string]any{"op": "commitment.create", "id": "C-other", "root": "W-other-root", "statement": "Other"}}, "justification": []any{},
			})
			rev = r.Revision

			if tc.Name == "evidence_record_observation_from_other_run" {
				r = env.admitMust(t, owner, map[string]any{
					"v": int64(1), "proposal_id": "p-setup-o2", "commitment": "C-notify",
					"base_revision": rev, "ops": []any{map[string]any{"op": OpObligationSet, "id": "O-2", "work": "W2", "version": int64(1), "title": "t", "observer": "observer:test", "verifier": "verifier:test", "definition_sha256": p.DefinitionSHA256, "environment_sha256": p.EnvironmentSHA256}}, "justification": []any{},
				})
				rev = r.Revision
				r = env.admitMust(t, planner, map[string]any{
					"v": int64(1), "proposal_id": "p-setup-v2", "commitment": "C-notify",
					"base_revision": rev, "ops": []any{map[string]any{"op": OpRunOpen, "id": "V-2", "obligation": "O-2", "result": "R-2"}}, "justification": []any{},
				})
				rev = r.Revision
			}

			prop := map[string]any{
				"v":             tc.Proposal["v"],
				"proposal_id":   tc.Proposal["proposal_id"],
				"commitment":    tc.Proposal["commitment"],
				"base_revision": rev,
				"ops":           tc.Proposal["ops"],
				"justification": tc.Proposal["justification"],
			}
			b := tc.Binding.toGate(t)
			got, err := env.admit(t, b, prop)
			if err != nil {
				t.Fatalf("Admit error: %v", err)
			}
			if got.Disposition != "rejected" || got.Code != tc.ExpectedCode {
				t.Errorf("%s = (%s, %s), want (rejected, %s)", tc.Name, got.Disposition, got.Code, tc.ExpectedCode)
			}
		})
	}
}

func strPtr(s string) *string { return &s }

func obsBinding(t *testing.T, env *workTestEnv, actor, commitment, runID string, cand map[string]any, p *workParity) gate.Binding {
	t.Helper()
	b := env.roleBinding("observer", actor, commitment, &runID)
	setWitness(t, &b, &gate.Witness{
		Candidate:   cand,
		Definition:  []byte(p.DefinitionUTF8),
		Environment: []byte(p.EnvironmentUTF8),
		Artifact:    []byte(p.ReportUTF8),
	})
	return b
}
