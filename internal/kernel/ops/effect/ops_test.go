package effect_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/artifacts"
	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/ops/decision"
	"github.com/lookmanrays/purser/internal/kernel/ops/effect"
	"github.com/lookmanrays/purser/internal/kernel/ops/work"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/store"
	"github.com/lookmanrays/purser/internal/kernel/view"
	"github.com/lookmanrays/purser/internal/testvectors"
)

func TestAC1_AlternativeCutoffOrders(t *testing.T) {
	defer guard(t)

	vector := testvectors.Lifecycle()
	names := []string{"revoke_then_authorize", "authorize_then_revoke", "expiry_then_authorize"}
	if len(vector.AlternativeCutoffOrders) != len(names) {
		t.Fatal("cutoff fixture does not cover the vector")
	}
	intent := vector.ImmutableEffect["intent"].(map[string]any)
	effectID, grantID := intent["effect"].(string), intent["grant"].(string)
	fixture := loadEffectTraces(t)
	for i, name := range names {
		t.Run(name, func(t *testing.T) {
			defer guard(t)

			want := vector.AlternativeCutoffOrders[i]
			results := fixture.run(t, name)
			cutoff := results["cutoff"]
			_, dispatches := cutoff.projection.Record("T1")
			released := cutoff.released
			wantDispatch, terminal := want["T1_dispatching_at_revocation"].(bool)
			if !terminal {
				wantDispatch = want["T1_dispatching"].(bool)
			}
			if dispatches != wantDispatch || released != wantDispatch {
				t.Fatalf("T1 projected = %t and fresh release = %t, want %t", dispatches, released, wantDispatch)
			}
			if dispatches {
				row, _ := cutoff.projection.Record("T1")
				if row.Fields["state"] != "dispatching" {
					t.Fatalf("T1 state = %v at cutoff", row.Fields["state"])
				}
				assertEffectObject(t, "cutoff details", cutoff.receipt.Details, map[string]any{
					"attempt": "T1", "effect": effectID, "state": "dispatching",
					"intent_digest": vector.ImmutableEffect["intent_digest"],
				})
			}
			grantCheckpoint := cutoff
			if terminal {
				grantCheckpoint = results["revoke"]
				settled := results["settle after revocation and expiry"]
				attempt, ok := settled.projection.Record("T1")
				if !ok || want["T1"] != "reconciled_happened" || attempt.Fields["state"] != "confirmed_happened" {
					t.Fatalf("T1 did not reconcile to the vector's %v: %#v", want["T1"], attempt)
				}
				if got := results["deny second attempt"].released; got != want["new_attempt_allowed"] {
					t.Fatalf("new release = %t, want %v", got, want["new_attempt_allowed"])
				}
			}
			grant, ok := grantCheckpoint.projection.Record(grantID)
			if !ok || view.GrantState(grant.Fields, grantCheckpoint.at) != want["grant"] {
				t.Fatalf("grant fields = %#v at %s, want vector state %v", grant.Fields, grantCheckpoint.at, want["grant"])
			}
			if got := syntheticTransitions(t, results); got != want["external_transition_count"] {
				t.Fatalf("synthetic transition count = %d, want %v", got, want["external_transition_count"])
			}
		})
	}
}

func TestAC2_AlternativeRecoveryObservations(t *testing.T) {
	defer guard(t)

	vectors := testvectors.Lifecycle().AlternativeRecovery
	names := []string{"fenced_writer", "writer_may_apply", "inconsistent_receipt"}
	if len(vectors) != len(names) {
		t.Fatal("recovery fixture does not cover the vector")
	}
	fixture := loadEffectTraces(t)
	for i, name := range names {
		t.Run(name, func(t *testing.T) {
			defer guard(t)

			want := vectors[i]
			results := fixture.run(t, name)
			recovered := results["recover first attempt"]
			attempt, ok := recovered.projection.Record("T1")
			if !ok || attempt.Fields["state"] != want["reconcile"] || recovered.receipt.Details["state"] != want["reconcile"] {
				t.Fatalf("T1 projection = %#v and receipt = %#v, want state %v",
					attempt, recovered.receipt.Details, want["reconcile"])
			}
			if total, retries := want["expected_total_targeted_effects_if_T2_lands"]; retries {
				if !results["fresh second attempt"].released || syntheticTransitions(t, results) != total {
					t.Fatalf("T2 release or synthetic transition count differs from the vector: %v", want)
				}
			} else if got := results["deny second attempt"].released; got != want["new_attempt_allowed"] {
				t.Fatalf("new release = %t, want %v", got, want["new_attempt_allowed"])
			}
		})
	}
}

func TestAC2_ReconciliationValidationAndLostAuthority(t *testing.T) {
	defer guard(t)

	runEffectCases(t, "observation_validates_exact_attempt_and_evidence", "reconcile_retired_assignment")
}

func TestAC3_GrantCutoffExpiryAndRevocation(t *testing.T) {
	defer guard(t)

	fixture := loadEffectTraces(t)
	for _, test := range []struct {
		name      string
		code      string
		inFlight  []any
		didRevoke bool
	}{
		{"expiry_then_authorize", "grant_expired", nil, false},
		{"revoke_then_authorize", "grant_revoked", []any{}, true},
		{"authorize_then_revoke", "ok", []any{"T1"}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			defer guard(t)

			got := fixture.run(t, test.name)
			if got["cutoff"].receipt.Code != test.code {
				t.Fatalf("cutoff code = %s, want %s", got["cutoff"].receipt.Code, test.code)
			}
			if test.didRevoke {
				revoke := effectEvent(t, got["revoke"], "GrantRevoked")
				assertEffectObject(t, "in-flight attempts", revoke.Data["in_flight"], test.inFlight)
			}
		})
	}
}

func TestAC4_CrossCommitmentRefConflicts(t *testing.T) {
	defer guard(t)

	fixture := loadEffectTraces(t)
	results := fixture.run(t, "cross_commitment_ref")
	if got := results["overlap from fresh base"]; got.receipt.Code != "ref_unresolved" || got.released {
		t.Fatalf("fresh overlapping authorization = %#v, released %t", got.receipt, got.released)
	}
	intent := testvectors.Lifecycle().ImmutableEffect["intent"].(map[string]any)
	key := "git_ref:" + fixture.binding(t, "ready", "bind immutable intent").GitPreparation.RepositoryInstance +
		":" + intent["resource"].(string)
	for _, check := range []struct {
		step   string
		change codec.Event
	}{
		{"stale across commitments", effectEvent(t, results["other cutoff"], "EffectDispatchAuthorized")},
		{"stale across completed attempt", effectEvent(t, results["settle other commitment"], "GitEffectObserved")},
	} {
		got := results[check.step]
		if got.receipt.Code != "stale_base" || got.released {
			t.Fatalf("%s = %#v, released %t", check.step, got.receipt, got.released)
		}
		assertEffectObject(t, check.step, got.receipt.Details,
			map[string]any{"conflicts": []any{map[string]any{"key": key, "changed": check.change.Revision}}})
	}
}

func TestAC5_ExactLogicalRetryReadsNoDependencies(t *testing.T) {
	defer guard(t)

	results := loadEffectTraces(t).run(t, "logical_and_transport_retries")
	logical := results["current logical receipt from old base"]
	transport := results["unchanged transport receipt"]
	original := results["original request"]
	if original.receipt.ProposalID == logical.receipt.ProposalID || logical.receipt.Revision <= original.receipt.Revision {
		t.Fatalf("logical retry did not record a fresh receipt: %#v", logical.receipt)
	}
	if len(logical.events) != 1 || logical.events[0].Type != "ProposalReceipted" {
		t.Fatalf("logical retry events = %v, want only a receipt", logical.events)
	}
	effectID := testvectors.Lifecycle().ImmutableEffect["intent"].(map[string]any)["effect"].(string)
	assertEffectObject(t, "logical retry details", logical.receipt.Details,
		map[string]any{"effect": effectID, "state": "confirmed_happened"})
	assertEffectObject(t, "transport retry preserved original", effectReceiptMap(transport.receipt), effectReceiptMap(original.receipt))
	if got := results["different intent"].receipt.Code; got != "intent_conflict" {
		t.Fatalf("different intent code = %s", got)
	}
}

func TestAC5_OperatorBindingAndAuthorityParity(t *testing.T) {
	defer guard(t)

	runEffectCases(t, "operator_validation", "operator_scope", "immutable_subject", "replacement_reads_earlier_grant",
		"invalidation_before_cutoff", "same_tree_no_changed_paths")
}

func TestAC5_LauncherCallerPredicates(t *testing.T) {
	defer guard(t)

	fixture := loadEffectTraces(t)
	env := newEffectTestGate(t)
	fixture.setup(t, env, "assigned")
	for _, raw := range fixture["helper_probes"].([]any) {
		probe := raw.(map[string]any)
		op := probe["op"].(map[string]any)
		binding := decodeEffectBinding(probe["binding"].(map[string]any))
		if got := effect.Bound(op, binding); got != probe["bound"] {
			t.Errorf("Bound(%s, %+v) = %t, want %v", op["op"], binding, got, probe["bound"])
		}
		if got := effect.ExecutorAccess(view.New(env.head.Projection), binding); got != probe["executor_access"] {
			t.Errorf("ExecutorAccess(%+v) = %t, want %v", binding, got, probe["executor_access"])
		}
	}
}

func TestAC6_ApprovalIssuesNamedGrant(t *testing.T) {
	defer guard(t)

	fixture := loadEffectTraces(t)
	results := fixture.run(t, "approved_future_grant")
	held, answered := results["future assignment grant"], results["answer grant"]
	grant := effectEvent(t, answered, "GrantIssued")
	if held.receipt.Code != "needs_principal" || answered.receipt.Details["state"] != "approved" {
		t.Fatalf("grant hold or approval did not take effect: %#v, %#v", held.receipt, answered.receipt)
	}
	want := make(map[string]any)
	for key, value := range held.proposal.Ops[0].(map[string]any) {
		if key != "op" {
			want[key] = value
		}
	}
	want["commitment"] = answered.proposal.Commitment
	want["principal"] = answered.receipt.ActorID
	assertEffectObject(t, "approved grant fields", grant.Data, want)
	if got := results["finalized origin"].receipt; got.Disposition != "admitted" || got.Revision != answered.receipt.Revision {
		t.Fatalf("finalized origin receipt = %#v", got)
	}
}

func TestAC6_GrantApprovalStalenessExpiryAndDenial(t *testing.T) {
	defer guard(t)

	runEffectCases(t, "approval_stale_expired_and_denied")
}

func TestAC7_ObservationsRetainCanonicalReferenceBytes(t *testing.T) {
	defer guard(t)

	results := loadEffectTraces(t).run(t, "canonical_observations")
	for _, name := range []string{"pending report has null fields", "terminal report has integer count and full ids"} {
		result := results[name]
		event := effectEvent(t, result, "GitEffectObserved")
		if event.Data["artifact_sha256"] != artifacts.Digest(result.artifact) {
			t.Fatalf("%s does not refer to the exact retained observation: %v", name, event.Data)
		}
	}
}

type effectTraces map[string]any

func loadEffectTraces(t *testing.T) effectTraces {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join("testdata", "ops", "traces.json"))
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := codec.DecodeObject(raw)
	if err != nil {
		t.Fatal(err)
	}
	return fixture
}

func (f effectTraces) setup(t *testing.T, env *effectTestGate, stage string) {
	t.Helper()

	for _, name := range f["stages"].([]any) {
		for _, raw := range f["setups"].(map[string]any)[name.(string)].([]any) {
			env.apply(t, raw.(map[string]any))
		}
		if name == stage {
			return
		}
	}
	t.Fatalf("unknown setup stage %q", stage)
}

func (f effectTraces) binding(t *testing.T, stage, label string) gate.Binding {
	t.Helper()

	for _, raw := range f["setups"].(map[string]any)[stage].([]any) {
		step := raw.(map[string]any)
		if step["name"] == label {
			return decodeEffectBinding(step["binding"].(map[string]any))
		}
	}
	t.Fatalf("missing step %q in %s", label, stage)
	return gate.Binding{}
}

func (f effectTraces) run(t *testing.T, name string) map[string]effectStep {
	t.Helper()

	c, ok := f["cases"].(map[string]any)[name].(map[string]any)
	if !ok {
		t.Fatalf("missing test case %q", name)
	}
	env := newEffectTestGate(t)
	f.setup(t, env, c["stage"].(string))
	results := make(map[string]effectStep)
	for _, raw := range c["steps"].([]any) {
		step := raw.(map[string]any)
		results[step["name"].(string)] = env.apply(t, step)
	}
	return results
}

func runEffectCases(t *testing.T, names ...string) {
	t.Helper()

	fixture := loadEffectTraces(t)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			defer guard(t)

			fixture.run(t, name)
		})
	}
}

type effectTestGate struct {
	gate      *gate.Gate
	store     *store.Store
	artifacts *artifacts.Store
	head      store.Snapshot
	at        time.Time
}

func newEffectTestGate(t *testing.T) *effectTestGate {
	t.Helper()

	dir := t.TempDir()
	reg := projection.Base()
	s, err := store.Open(filepath.Join(dir, "effects.db"), store.Options{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	a, err := artifacts.Open(filepath.Join(dir, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	env := &effectTestGate{store: s, artifacts: a}
	env.gate = gate.New(gate.Options{Store: s, Artifacts: a, Clock: func() time.Time { return env.at }})
	for _, register := range []func(*gate.Gate, *projection.Registry) error{work.Register, decision.Register, effect.Register} {
		if err := register(env.gate, reg); err != nil {
			t.Fatal(err)
		}
	}
	if err := gate.RegisterM1(env.gate); err != nil {
		t.Fatal(err)
	}
	env.head, err = s.Initialize()
	if err != nil {
		t.Fatal(err)
	}
	return env
}

type effectStep struct {
	receipt    projection.Receipt
	proposal   gate.Proposal
	released   bool
	events     []codec.Event
	projection projection.Projection
	artifact   []byte
	at         time.Time
}

func (env *effectTestGate) apply(t *testing.T, step map[string]any) effectStep {
	t.Helper()

	before := env.head.Revision
	label := step["name"].(string)
	var err error
	env.at, err = codec.ParseTime(step["at"].(string))
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	raw, err := codec.Encode(step["proposal"])
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	p, err := gate.ParseProposal(raw)
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	b := decodeEffectBinding(step["binding"].(map[string]any))
	result := effectStep{proposal: p, at: env.at}
	var found bool
	switch {
	case step["lookup"] == true:
		result.receipt, found, err = env.gate.Redelivery(b, raw)
		if err == nil && found != (step["receipt"] != nil) {
			t.Fatalf("%s: lookup found = %t", label, found)
		}
	case step["release"] != nil:
		result.receipt, result.released, err = env.gate.AuthorizeAttempt(b, raw)
		if err == nil && result.released != step["release"] {
			t.Fatalf("%s: release = %t, want %v", label, result.released, step["release"])
		}
	default:
		result.receipt, err = env.gate.Admit(b, raw)
	}
	if want, rejectedAtIngress := step["error"]; rejectedAtIngress {
		var typed *codec.Error
		if !errors.As(err, &typed) || typed.Code != want || result.receipt.Revision != 0 {
			t.Fatalf("%s: receipt = %#v, error = %v, want empty receipt and %v", label, result.receipt, err, want)
		}
	} else {
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		if want := step["receipt"]; want != nil {
			assertEffectObject(t, label+" receipt", effectReceiptMap(result.receipt), want)
		}
	}
	result.projection, result.events = env.checkCommit(t, label, before, p, b, step, result.receipt)
	if proof, ok := step["artifact"].(map[string]any); ok {
		sha := proof["sha256"].(string)
		result.artifact, err = env.artifacts.Get(sha)
		if err != nil || !bytes.Equal(result.artifact, []byte(proof["text"].(string))) {
			t.Fatalf("%s: retained artifact %s = %q, err = %v, want %q", label, sha, result.artifact, err, proof["text"])
		}
	}
	return result
}

func (env *effectTestGate) checkCommit(t *testing.T, label string, before int64, p gate.Proposal, b gate.Binding,
	step map[string]any, receipt projection.Receipt) (projection.Projection, []codec.Event) {
	t.Helper()

	head, err := env.store.Snapshot(nil)
	if err != nil {
		t.Fatalf("%s: snapshot: %v", label, err)
	}
	env.head = head
	want, appended := step["events"].([]any)
	if !appended {
		if head.Revision != before {
			t.Fatalf("%s: head advanced to %d from %d", label, head.Revision, before)
		}
		return head.Projection, nil
	}
	if head.Revision != before+int64(len(want))+1 {
		t.Fatalf("%s: head advanced by %d events, want %d", label, head.Revision-before, len(want)+1)
	}
	events, err := env.store.Events(before+1, head.Revision)
	if err != nil || len(events) != len(want)+1 {
		t.Fatalf("%s: read events: %v, got %d events", label, err, len(events))
	}
	for i, event := range events[:len(want)] {
		assertEffectObject(t, fmt.Sprintf("%s event %d", label, i), map[string]any{
			"type": event.Type, "event_version": event.EventVersion, "data": event.Data,
		}, want[i])
	}
	final := events[len(want)]
	if final.Type != "ProposalReceipted" || final.ActorID != b.ActorID || final.ProposalID != p.ProposalID {
		t.Fatalf("%s: final event is not the proposal's receipt: %#v", label, final)
	}
	persisted, ok := head.Projection.Receipt(b.ActorID, p.ProposalID)
	if !ok {
		t.Fatalf("%s: committed receipt is missing from projection", label)
	}
	assertEffectObject(t, label+" durable receipt", effectReceiptMap(persisted), effectReceiptMap(receipt))
	return head.Projection, events
}

func effectEvent(t *testing.T, step effectStep, kind string) codec.Event {
	t.Helper()

	for _, event := range step.events {
		if event.Type == kind {
			return event
		}
	}
	t.Fatalf("proposal %s emitted no %s event", step.proposal.ProposalID, kind)
	return codec.Event{}
}

// Count transitions attested by retained synthetic observations.
func syntheticTransitions(t *testing.T, results map[string]effectStep) int64 {
	t.Helper()

	var count int64
	for _, step := range results {
		if len(step.artifact) == 0 {
			continue
		}
		report, err := codec.DecodeObject(step.artifact)
		if err != nil {
			t.Fatal(err)
		}
		matches, _ := report["matching_transitions"].(int64)
		count += matches
	}
	return count
}

func decodeEffectBinding(m map[string]any) gate.Binding {
	b := gate.Binding{
		ActorID:     m["actor_id"].(string),
		Role:        m["role"].(string),
		PrincipalID: m["principal_id"].(string),
		Commitment:  effectOptional[string](m["commitment"]),
		Assignment:  effectOptional[string](m["assignment"]),
	}
	if p, ok := m["git_preparation"].(map[string]any); ok {
		paths := make([]string, 0, len(p["changed_paths"].([]any)))
		for _, path := range p["changed_paths"].([]any) {
			paths = append(paths, path.(string))
		}
		b.GitPreparation = &gate.GitPreparation{
			IntentDigest:       p["intent_digest"].(string),
			RepositoryInstance: p["repository_instance"].(string),
			ChangedPaths:       paths,
		}
	}
	if p, ok := m["git_observation"].(map[string]any); ok {
		b.GitObservation = &gate.GitObservation{
			IntentDigest:        p["intent_digest"].(string),
			RepositoryInstance:  p["repository_instance"].(string),
			Attempt:             p["attempt"].(string),
			State:               p["state"].(string),
			Reason:              p["reason"].(string),
			Repository:          p["repository"].(string),
			Resource:            p["resource"].(string),
			ExpectedOld:         p["expected_old"].(string),
			Target:              p["target"].(string),
			BranchTip:           effectOptional[string](p["branch_tip"]),
			ReceiptRef:          p["receipt_ref"].(string),
			ReceiptTarget:       effectOptional[string](p["receipt_target"]),
			WriterQuiescent:     p["writer_quiescent"].(bool),
			HistoryIntact:       p["history_intact"].(bool),
			MatchingTransitions: effectOptional[int64](p["matching_transitions"]),
		}
	}
	if p, ok := m["premise"].(map[string]any); ok {
		b.Premise = &gate.Premise{Artifact: []byte(p["artifact_utf8"].(string))}
	}
	return b
}

func effectOptional[T string | int64](v any) *T {
	if v == nil {
		return nil
	}
	return new(v.(T))
}

func effectReceiptMap(r projection.Receipt) map[string]any {
	return map[string]any{"actor_id": r.ActorID, "proposal_id": r.ProposalID, "digest": r.Digest,
		"disposition": r.Disposition, "code": r.Code, "details": r.Details, "revision": r.Revision}
}

func assertEffectObject(t *testing.T, label string, got, want any) {
	t.Helper()

	gotRaw, err := codec.Encode(got)
	if err != nil {
		t.Fatalf("%s: encode got: %v", label, err)
	}
	wantRaw, err := codec.Encode(want)
	if err != nil {
		t.Fatalf("%s: encode want: %v", label, err)
	}
	if !bytes.Equal(gotRaw, wantRaw) {
		t.Fatalf("%s\ngot  %s\nwant %s", label, gotRaw, wantRaw)
	}
}
