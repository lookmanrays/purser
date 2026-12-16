package gate

import (
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/store"
	"github.com/lookmanrays/purser/internal/testvectors"
)

type successReceiptOperator struct {
	name  string
	apply func(Tentative, *ReadSet) Outcome
}

func (o successReceiptOperator) Name() string { return o.name }

func (o successReceiptOperator) Apply(state Tentative, _ map[string]any, reads *ReadSet) (Outcome, error) {
	return o.apply(state, reads), nil
}

type successReceiptApprover struct {
	successReceiptOperator
	approve func(Tentative) Outcome
}

func (o successReceiptApprover) Approve(state Tentative, _ map[string]any) (Outcome, error) {
	return o.approve(state), nil
}

func withSuccessReceiptDetails(t *testing.T, outcome Outcome, details map[string]any) Outcome {
	t.Helper()
	field := reflect.ValueOf(&outcome).Elem().FieldByName("Details")
	if !field.IsValid() || !field.CanSet() || field.Type() != reflect.TypeOf(details) {
		t.Error("Outcome.Details is missing or is not a settable map[string]any")
		return outcome
	}
	field.Set(reflect.ValueOf(details))
	return outcome
}

type successReceiptFixture struct {
	journal     *store.Store
	gate        *Gate
	path        string
	registry    *projection.Registry
	at          time.Time
	owner       Binding
	commitment  string
	holdExpires string
}

func newSuccessReceiptFixture(t *testing.T, registry *projection.Registry) *successReceiptFixture {
	t.Helper()
	w := testvectors.Wire()
	at, err := codec.ParseTime(w.ClockByBatch[0])
	if err != nil {
		t.Fatalf("parse fixture clock: %v", err)
	}
	f := &successReceiptFixture{
		path:        filepath.Join(t.TempDir(), "journal.db"),
		registry:    registry,
		at:          at,
		owner:       bindingFromWire(w),
		commitment:  w.Proposals[0]["commitment"].(string),
		holdExpires: w.Proposals[1]["ops"].([]any)[0].(map[string]any)["expires_at"].(string),
	}
	f.open(t)
	t.Cleanup(func() { f.close(t) })
	if _, err := f.journal.Initialize(); err != nil {
		t.Fatalf("initialize journal: %v", err)
	}
	r := f.admit(t, f.owner, encodeProposal(t, w.Proposals[0]))
	assertSuccessReceipt(t, r, "admitted", "ok", map[string]any{})
	return f
}

func (f *successReceiptFixture) open(t *testing.T) {
	t.Helper()
	s, err := store.Open(f.path, store.Options{Registry: f.registry})
	if err != nil {
		t.Fatalf("open journal: %v", err)
	}
	f.journal = s
	f.gate = newTestGate(t, s, func() time.Time { return f.at })
}

func (f *successReceiptFixture) close(t *testing.T) {
	t.Helper()
	if err := f.journal.Close(); err != nil {
		t.Fatalf("close journal: %v", err)
	}
}

func (f *successReceiptFixture) register(t *testing.T, op Operator) map[string]any {
	t.Helper()
	if err := f.gate.Register(op); err != nil {
		t.Fatalf("register %s: %v", op.Name(), err)
	}
	return map[string]any{"op": op.Name()}
}

func (f *successReceiptFixture) proposal(t *testing.T, id string, base int64, ops ...any) []byte {
	t.Helper()
	return encodeProposal(t, map[string]any{
		"v": int64(1), "proposal_id": id, "commitment": f.commitment,
		"base_revision": base, "ops": ops, "justification": []any{},
	})
}

func (f *successReceiptFixture) admit(t *testing.T, b Binding, raw []byte) projection.Receipt {
	t.Helper()
	r, err := f.gate.Admit(b, raw)
	if err != nil {
		t.Fatalf("admit %s: %v", raw, err)
	}
	return r
}

func (f *successReceiptFixture) head(t *testing.T) store.Snapshot {
	t.Helper()
	snap, err := f.journal.Snapshot(nil)
	if err != nil {
		t.Fatalf("read journal head: %v", err)
	}
	return snap
}

func (f *successReceiptFixture) assertEvents(t *testing.T, after int64, r projection.Receipt, details map[string]any, types ...string) {
	t.Helper()
	head := f.head(t)
	events, err := f.journal.Events(after+1, head.Revision)
	if err != nil {
		t.Fatalf("read appended events: %v", err)
	}
	var gotTypes []string
	for _, event := range events {
		gotTypes = append(gotTypes, event.Type)
	}
	if !slices.Equal(gotTypes, types) || head.Revision != r.Revision {
		t.Fatalf("appended %v at head %d, want %v ending at receipt revision %d", gotTypes, head.Revision, types, r.Revision)
	}
	last := events[len(events)-1]
	if last.BatchStart != after+1 || last.BatchSize != int64(len(types)) {
		t.Errorf("receipt batch = (%d, %d), want (%d, %d)", last.BatchStart, last.BatchSize, after+1, len(types))
	}
	if got := last.Data["details"]; !reflect.DeepEqual(got, details) {
		t.Errorf("stored receipt details = %#v, want %#v", got, details)
	}
}

func assertSuccessReceipt(t *testing.T, receipt projection.Receipt, disposition, code string, details map[string]any) {
	t.Helper()
	if receipt.Disposition != disposition || receipt.Code != code {
		t.Fatalf("receipt = %s/%s, want %s/%s", receipt.Disposition, receipt.Code, disposition, code)
	}
	if !reflect.DeepEqual(receipt.Details, details) && (len(receipt.Details) != 0 || len(details) != 0) {
		t.Errorf("returned receipt details = %#v, want %#v", receipt.Details, details)
	}
}

func successReceiptMarker(state Tentative) codec.EventSpec {
	return codec.EventSpec{
		Type: "FixtureMarked", EventVersion: 1,
		Data: map[string]any{"id": "M-success-receipt", "commitment": state.Commitment, "mark": "ready"},
	}
}

func TestAC1_SuccessReceiptEventlessDetailsSurviveReplayAndRedelivery(t *testing.T) {
	defer guard(t)
	// EffectAuthority.test_unresolved_retry_absence_and_consumption_bind_all_public_paths
	// records m4-23 when bind() retries the same intent after Good-landed.
	log := testvectors.Golden("test_effects.test_unresolved_retry_absence_and_consumption_bind_all_public_paths")
	index := slices.IndexFunc(log.Events, func(e testvectors.GoldenEvent) bool {
		return e.Type == "ProposalReceipted" && e.ProposalID == "m4-23"
	})
	if index < 0 || log.Events[index].BatchSize != 1 {
		t.Fatal("eventless effect request receipt missing from the reference log")
	}
	golden := log.Events[index].Data
	details := golden["details"].(map[string]any)
	f := newSuccessReceiptFixture(t, projection.Base())
	var applyCalls int
	op := successReceiptOperator{name: "fixture.success_receipt_eventless", apply: func(_ Tentative, _ *ReadSet) Outcome {
		applyCalls++
		return withSuccessReceiptDetails(t, Outcome{}, maps.Clone(details))
	}}
	rawOp := f.register(t, op)
	before := f.head(t)
	raw := f.proposal(t, "p-success-receipt-eventless", before.Revision, rawOp)
	r := f.admit(t, f.owner, raw)
	assertSuccessReceipt(t, r, golden["disposition"].(string), golden["code"].(string), details)
	f.assertEvents(t, before.Revision, r, details, "ProposalReceipted")
	head := f.head(t)
	if applyCalls != 2 {
		t.Errorf("operator called %d times on initial delivery, want validation and apply", applyCalls)
	}
	callsBeforeRetry := applyCalls

	f.close(t)
	f.open(t)
	replay, err := f.journal.Replay(nil)
	if err != nil {
		t.Fatalf("cold replay: %v", err)
	}
	if replay.Revision != head.Revision || replay.HeadHash != head.HeadHash {
		t.Fatalf("cold replay head = %d/%s, want %d/%s", replay.Revision, replay.HeadHash, head.Revision, head.HeadHash)
	}
	saved, ok := replay.Projection.Receipt(f.owner.ActorID, r.ProposalID)
	if !ok || !reflect.DeepEqual(saved, r) {
		t.Errorf("cold replay receipt = (%+v, %t), want %+v", saved, ok, r)
	}
	f.register(t, op)
	got, ok, err := f.gate.Redelivery(f.owner, raw)
	if err != nil || !ok || !reflect.DeepEqual(got, r) {
		t.Errorf("Redelivery = (%+v, %t, %v), want (%+v, true, nil)", got, ok, err, r)
	}
	if got := f.admit(t, f.owner, raw); !reflect.DeepEqual(got, r) {
		t.Errorf("exact Admit retry = %+v, want %+v", got, r)
	}
	after := f.head(t)
	if after.Revision != head.Revision || after.HeadHash != head.HeadHash || applyCalls != callsBeforeRetry {
		t.Errorf("redelivery changed head or apply calls: before %d/%s, %d calls, after %d/%s, %d calls",
			head.Revision, head.HeadHash, callsBeforeRetry, after.Revision, after.HeadHash, applyCalls)
	}
}

func TestAC2_SuccessReceiptUsesFinalTentativeApplyDetails(t *testing.T) {
	defer guard(t)
	for _, tc := range []struct {
		name       string
		fromMarker bool
		final      map[string]any
		stale      bool
	}{
		{name: "details from tentative record", fromMarker: true, final: map[string]any{"state": "ready"}},
		{name: "explicit empty object", final: map[string]any{}},
		{name: "nil details"},
		{name: "conflicts precede tentative apply", stale: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			f := newSuccessReceiptFixture(t, newFixtureRegistry(t))
			start := f.head(t)
			var phases []string
			first := f.register(t, successReceiptOperator{name: "fixture.success_receipt_first", apply: func(state Tentative, _ *ReadSet) Outcome {
				phases = append(phases, "first")
				outcome := Outcome{Events: []codec.EventSpec{successReceiptMarker(state)}}
				return withSuccessReceiptDetails(t, outcome, map[string]any{"source": "first"})
			}})
			second := f.register(t, successReceiptOperator{name: "fixture.success_receipt_second", apply: func(state Tentative, reads *ReadSet) Outcome {
				reads.Record(f.commitment)
				record, ok := state.Projection.Record("M-success-receipt")
				if !ok {
					phases = append(phases, "second on committed start")
					return withSuccessReceiptDetails(t, Outcome{}, map[string]any{"source": "second validation"})
				}
				phases = append(phases, "second on tentative state")
				if tc.fromMarker {
					return withSuccessReceiptDetails(t, Outcome{}, map[string]any{"state": record.Fields["mark"]})
				}
				return withSuccessReceiptDetails(t, Outcome{}, tc.final)
			}})
			wantPhases := []string{"first", "second on committed start"}
			base := start.Revision
			if tc.stale {
				base = 0
			}
			r := f.admit(t, f.owner, f.proposal(t, "p-success-receipt-two-ops", base, first, second))
			if tc.stale {
				commitment, ok := start.Projection.Record(f.commitment)
				if !ok {
					t.Fatal("fixture commitment missing")
				}
				details := map[string]any{"conflicts": []any{map[string]any{"key": f.commitment, "changed": commitment.Changed}}}
				assertSuccessReceipt(t, r, "rejected", "stale_base", details)
				f.assertEvents(t, start.Revision, r, details, "ProposalReceipted")
			} else {
				wantPhases = append(wantPhases, "first", "second on tentative state")
				details := tc.final
				if details == nil {
					details = map[string]any{}
				}
				assertSuccessReceipt(t, r, "admitted", "ok", details)
				f.assertEvents(t, start.Revision, r, details, "FixtureMarked", "ProposalReceipted")
			}
			if !slices.Equal(phases, wantPhases) {
				t.Errorf("operator calls = %v, want %v", phases, wantPhases)
			}
		})
	}
}

func TestAC3_SuccessReceiptDoesNotOverrideRejectionOrApproval(t *testing.T) {
	defer guard(t)
	f := newSuccessReceiptFixture(t, newFixtureRegistry(t))
	otherDetails := map[string]any{"source": "successful operator"}
	rejectionDetails := map[string]any{"field": "paths"}
	first := f.register(t, successReceiptOperator{name: "fixture.success_receipt_before_rejection", apply: func(state Tentative, _ *ReadSet) Outcome {
		outcome := Outcome{Events: []codec.EventSpec{successReceiptMarker(state)}}
		return withSuccessReceiptDetails(t, outcome, otherDetails)
	}})
	second := f.register(t, successReceiptOperator{name: "fixture.success_receipt_rejection", apply: func(state Tentative, reads *ReadSet) Outcome {
		reads.Record("M-success-receipt")
		if _, ok := state.Projection.Record("M-success-receipt"); !ok {
			return withSuccessReceiptDetails(t, Outcome{}, otherDetails)
		}
		outcome := Outcome{Rejection: &Rejection{Code: "scope_mismatch", Details: maps.Clone(rejectionDetails)}}
		return withSuccessReceiptDetails(t, outcome, otherDetails)
	}})
	before := f.head(t).Revision
	refused := f.admit(t, f.owner, f.proposal(t, "p-success-receipt-refused", before, first, second))
	assertSuccessReceipt(t, refused, "rejected", "scope_mismatch", rejectionDetails)
	f.assertEvents(t, before, refused, rejectionDetails, "ProposalReceipted")

	var approveCalls int
	holdOp := f.register(t, successReceiptApprover{
		successReceiptOperator: successReceiptOperator{name: "fixture.success_receipt_hold", apply: func(_ Tentative, _ *ReadSet) Outcome {
			outcome := Outcome{Hold: &Hold{ExpiresAt: f.holdExpires, Reads: []string{f.commitment}}}
			return withSuccessReceiptDetails(t, outcome, otherDetails)
		}},
		approve: func(state Tentative) Outcome {
			approveCalls++
			outcome := Outcome{Events: []codec.EventSpec{successReceiptMarker(state)}}
			return withSuccessReceiptDetails(t, outcome, otherDetails)
		},
	})
	requester := Binding{
		ActorID: "planner:test", Role: "planner", PrincipalID: f.owner.PrincipalID, Commitment: &f.commitment,
	}
	raw := f.proposal(t, "p-success-receipt-held", refused.Revision, holdOp)
	request, err := ParseProposal(raw)
	if err != nil {
		t.Fatalf("parse held proposal: %v", err)
	}
	digest, err := RequestDigest(requester, request)
	if err != nil {
		t.Fatalf("derive held proposal digest: %v", err)
	}
	approvalID := "a:" + digest // gate.Admission.hold derives the ID from the request digest.
	originDetails := map[string]any{"approval_id": approvalID}
	held := f.admit(t, requester, raw)
	assertSuccessReceipt(t, held, "pending", "needs_principal", originDetails)
	f.assertEvents(t, refused.Revision, held, originDetails, "ApprovalRequested", "ProposalReceipted")

	answer := f.admit(t, f.owner, f.proposal(t, "p-success-receipt-answer", held.Revision, map[string]any{
		"op": "approval.answer", "id": approvalID, "request_digest": digest, "decision": "approve",
	}))
	answerDetails := map[string]any{"approval_id": approvalID, "state": "approved"}
	assertSuccessReceipt(t, answer, "admitted", "ok", answerDetails)
	f.assertEvents(t, held.Revision, answer, answerDetails, "ApprovalResolved", "FixtureMarked", "ProposalReceipted", "ProposalReceipted")
	head := f.head(t)
	origin := f.admit(t, requester, raw)
	assertSuccessReceipt(t, origin, "admitted", "ok", originDetails)
	savedOrigin, ok := head.Projection.Receipt(requester.ActorID, request.ProposalID)
	if !ok || !reflect.DeepEqual(origin, savedOrigin) || origin.Digest != digest || origin.Revision != answer.Revision {
		t.Errorf("finalized origin = %+v, saved origin = (%+v, %t), answer revision = %d",
			origin, savedOrigin, ok, answer.Revision)
	}
	after := f.head(t)
	if after.Revision != head.Revision || after.HeadHash != head.HeadHash || approveCalls != 1 {
		t.Errorf("approval or redelivery changed head or call count: before %d/%s, after %d/%s, Approve calls = %d",
			head.Revision, head.HeadHash, after.Revision, after.HeadHash, approveCalls)
	}
}
