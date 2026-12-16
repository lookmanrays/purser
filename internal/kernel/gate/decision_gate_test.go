package gate_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/lookmanrays/purser/internal/kernel/artifacts"
	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/projection"
)

// The typed Go premise can only contain bytes. The table covers the premise
// and combined-proof branches that can be represented at the Go boundary.
const decisionPremiseParity = `{
  "_comment": "Generated under python3.14 -I -B by calling gate.authenticate on tests.test_work.role bindings, using artifacts.MAX_WITNESS_BYTES and b'x' repeated size times. The independent Witness uses a valid artifact.bytes candidate with an all-zero SHA-256 digest and empty byte fields.",
  "cases": [
    {"name":"one_byte","role":"observer","size":1,"witness":false,"result":"ok"},
    {"name":"at_limit","role":"observer","size":8388608,"witness":false,"result":"ok"},
    {"name":"empty","role":"observer","size":0,"witness":false,"result":"unauthenticated"},
    {"name":"oversize","role":"observer","size":8388609,"witness":false,"result":"unauthenticated"},
    {"name":"non_observer","role":"planner","size":1,"witness":false,"result":"unauthenticated"},
    {"name":"with_witness","role":"observer","size":1,"witness":true,"result":"unauthenticated"}
  ]
}`

func decisionPremiseField(t *testing.T, binding *gate.Binding) reflect.Value {
	t.Helper()
	field := reflect.ValueOf(binding).Elem().FieldByName("Premise")
	if !field.IsValid() || field.Type() != reflect.TypeFor[*gate.Premise]() {
		t.Fatal("Binding.Premise must be an exported *gate.Premise field")
	}
	return field
}

func TestAC1_DecisionPremiseIngressAndProofCopy(t *testing.T) {
	defer guardReadOrder(t)

	var fixture struct {
		Cases []struct {
			Name    string
			Role    string
			Size    int
			Witness bool
			Result  string
		}
	}
	if err := json.Unmarshal([]byte(decisionPremiseParity), &fixture); err != nil {
		t.Fatalf("read reference premise cases: %v", err)
	}
	for _, probe := range fixture.Cases {
		t.Run(probe.Name, func(t *testing.T) {
			defer guardReadOrder(t)

			f := newStartFixture(t, nil)
			before := f.snapshot(t)
			binding := f.binding(probe.Role, probe.Role+":test", "")
			payload := bytes.Repeat([]byte{'x'}, probe.Size)
			premise := &gate.Premise{Artifact: payload}
			decisionPremiseField(t, &binding).Set(reflect.ValueOf(premise))
			if probe.Witness {
				binding.Witness = &gate.Witness{Candidate: map[string]any{
					"kind": "artifact.bytes", "algorithm": "sha256", "digest": strings.Repeat("0", 64),
				}}
			}

			calls := 0
			op := f.register(t, startOperator{name: "test.decision-premise", apply: func(state gate.Tentative, _ map[string]any, _ *gate.ReadSet) gate.Outcome {
				calls++
				if probe.Result != "ok" {
					t.Fatal("operator evaluated an unauthenticated premise")
				}
				got := decisionPremiseField(t, &state.Binding).Interface().(*gate.Premise)
				if got == nil || !bytes.Equal(got.Artifact, payload) {
					t.Fatal("operator did not receive the admitted proof bytes")
				}
				if &got.Artifact[0] == &payload[0] {
					t.Error("admitted proof shares the caller's byte storage")
				}
				if _, err := state.Artifacts.Put(got.Artifact); err != nil {
					t.Fatalf("stage proof artifact: %v", err)
				}
				return gate.Outcome{}
			}})
			receipt, err := f.gate.Admit(binding, f.proposal(t, before.Revision, op))
			if probe.Result != "ok" {
				typed, ok := errors.AsType[*codec.Error](err)
				if !ok || typed.Code != probe.Result || !reflect.DeepEqual(receipt, projection.Receipt{}) {
					t.Errorf("admit = (%+v, %v), want %s without receipt", receipt, err, probe.Result)
				}
				after := f.snapshot(t)
				if after.Revision != before.Revision || after.HeadHash != before.HeadHash || len(f.artifactTree(t)) != 0 {
					t.Error("unauthenticated admission changed the journal or artifact store")
				}
				return
			}
			if err != nil || receipt.Disposition != "admitted" || receipt.Code != probe.Result || calls == 0 {
				t.Fatalf("admit = (%+v, %v), evaluated %d times, want admitted/%s", receipt, err, calls, probe.Result)
			}
			f.events(t, before.Revision, receipt, "ProposalReceipted")
			wantDecisionArtifact(t, f, payload)
		})
	}
}

func wantDecisionArtifact(t *testing.T, f *startFixture, payload []byte) {
	t.Helper()
	digest := artifacts.Digest(payload)
	got, err := f.artifacts.Get(digest)
	if err != nil || !bytes.Equal(got, payload) {
		t.Errorf("durable artifact %s has %d bytes, err %v, want %d matching bytes", digest, len(got), err, len(payload))
	}
}

func TestAC2_DecisionOperatorSeesHistoricalBaseAndCommittedStart(t *testing.T) {
	defer guardReadOrder(t)

	for _, probe := range []string{"earlier_boundary", "zero", "head", "inside_batch"} {
		t.Run(probe, func(t *testing.T) {
			defer guardReadOrder(t)

			f := newStartReadFixture(t)
			prior := f.snapshot(t)
			f.send(t, f.owner, startSet(startPointer, startNewKey))
			head := f.snapshot(t)
			base := head.Revision
			var historical *projection.Projection
			switch probe {
			case "earlier_boundary":
				base, historical = prior.Revision, &prior.Projection
			case "zero":
				base = 0
			case "inside_batch":
				base = head.Revision - 1
			}
			calls := 0
			op := f.register(t, startOperator{name: "test.decision-base", apply: func(state gate.Tentative, _ map[string]any, _ *gate.ReadSet) gate.Outcome {
				calls++
				if probe == "inside_batch" {
					t.Fatal("operator evaluated a revision inside a committed batch")
				}
				if state.Revision != head.Revision || !reflect.DeepEqual(state.Projection.Map(), head.Projection.Map()) {
					t.Errorf("operator did not see the committed start at %d", head.Revision)
				}
				field := reflect.ValueOf(state).FieldByName("Base")
				if !field.IsValid() || field.Type() != reflect.TypeFor[*projection.Projection]() {
					t.Fatal("Tentative.Base must be an exported *projection.Projection field")
				}
				got := field.Interface().(*projection.Projection)
				if historical == nil {
					if got != nil {
						t.Errorf("Tentative.Base at %d must be nil", base)
					}
				} else if got == nil || !reflect.DeepEqual(got.Map(), historical.Map()) {
					t.Errorf("Tentative.Base does not match the stored projection at %d", base)
				}
				return gate.Outcome{}
			}})

			receipt := f.admit(t, f.owner, f.proposal(t, base, op))
			if probe == "inside_batch" {
				wantReadOrderRejection(t, receipt, "bad_revision", map[string]any{})
			} else if receipt.Code != "ok" || receipt.Disposition != "admitted" || calls == 0 {
				t.Errorf("receipt = %+v, evaluated %d times, want admitted/ok", receipt, calls)
			}
			f.events(t, head.Revision, receipt, "ProposalReceipted")
		})
	}
}

const (
	decisionMembershipEvent = "DecisionGateFixtureMembership"
	decisionFixtureEdgeKind = "depends_on"
	decisionFixtureMember   = "W3"
	decisionFixtureSupport  = "D-old"
	decisionFixtureRecord   = "fixture-record"
	decisionFixtureResult   = "fixture-result"
)

func registerDecisionGateReducers(reg *projection.Registry) error {
	if err := registerStartReducer(reg); err != nil {
		return err
	}
	return reg.Register(decisionMembershipEvent, 1, func(p projection.Projection, data map[string]any, rev, _ int64) (projection.Projection, projection.Changes, error) {
		edge := projection.Edge{Kind: decisionFixtureEdgeKind, FromID: decisionFixtureMember, ToID: data["support"].(string), Changed: rev}
		p.Edges = slices.Clone(p.Edges)
		if data["present"].(bool) {
			p.Edges = append(p.Edges, edge)
			return p, projection.Changes{Edges: []projection.Edge{edge}}, nil
		}
		p.Edges = slices.DeleteFunc(p.Edges, func(other projection.Edge) bool {
			return other.Kind == edge.Kind && other.FromID == edge.FromID && other.ToID == edge.ToID
		})
		return p, projection.Changes{Removed: []projection.Edge{edge}}, nil
	})
}

func TestAC3_DecisionCollectionReadFindsTransientCommittedMembership(t *testing.T) {
	defer guardReadOrder(t)

	// The reference trace removes W3 -> D-old after adding it. Running the
	// same two ops in one Python proposal still reports the removal revision.
	// Use a fixture event and an earlier record update to exercise the gate's
	// extractor and combined ordering independently of the decision operators.
	f := newStartFixture(t, registerDecisionGateReducers)
	history := f.register(t, startOperator{name: "test.decision-history", apply: func(state gate.Tentative, fields map[string]any, _ *gate.ReadSet) gate.Outcome {
		record := codec.EventSpec{Type: startSetEvent, EventVersion: 1, Data: map[string]any{
			"id": decisionFixtureRecord, "commitment": state.Commitment, "target": fields["target"],
		}}
		if fields["target"] == "initial" {
			return gate.Outcome{Events: []codec.EventSpec{record}}
		}
		events := []codec.EventSpec{record}
		for _, present := range []bool{true, false} {
			events = append(events, codec.EventSpec{Type: decisionMembershipEvent, EventVersion: 1,
				Data: map[string]any{"support": decisionFixtureSupport, "present": present},
			})
		}
		return gate.Outcome{Events: events}
	}})
	base := f.send(t, f.owner, map[string]any{"op": history["op"], "target": "initial"}).Revision
	changed := f.send(t, f.owner, map[string]any{"op": history["op"], "target": "changed"})
	f.events(t, base, changed, startSetEvent, decisionMembershipEvent, decisionMembershipEvent, "ProposalReceipted")
	before := f.snapshot(t)
	if got := before.Projection.EdgesTo(decisionFixtureEdgeKind, decisionFixtureSupport); len(got) != 0 {
		t.Fatalf("transient membership remains at the head: %v", got)
	}

	const collection = "depends_on:incoming:" + decisionFixtureSupport
	extractions := 0
	family := gate.NewCollectionFamily(func(event codec.Event) []string {
		extractions++
		if event.Type == decisionMembershipEvent && event.Data["support"] == decisionFixtureSupport {
			return []string{collection}
		}
		return nil
	})
	payload := []byte("Observed the exponential retry requirement via the approved fixture input.")
	staged := 0
	probe := f.register(t, startOperator{name: "test.decision-collection", apply: func(state gate.Tentative, _ map[string]any, reads *gate.ReadSet) gate.Outcome {
		reads.Record(decisionFixtureRecord)
		reads.Collection(family, collection)
		digest, err := state.Artifacts.Put(payload)
		if err != nil {
			t.Fatalf("stage collection probe artifact: %v", err)
		}
		staged++
		return gate.Outcome{Events: []codec.EventSpec{{Type: startSetEvent, EventVersion: 1, Data: map[string]any{
			"id": decisionFixtureResult, "commitment": state.Commitment, "target": digest,
		}}}}
	}})

	refusal := f.admit(t, f.owner, f.proposal(t, base, probe))
	wantReadOrderRejection(t, refusal, "stale_base", map[string]any{"conflicts": []any{
		map[string]any{"key": collection, "changed": base + 3},
		map[string]any{"key": decisionFixtureRecord, "changed": base + 1},
	}})
	f.events(t, before.Revision, refusal, "ProposalReceipted")
	if tree := f.artifactTree(t); staged != 1 || len(tree) != 0 {
		t.Errorf("stale proposal staged %d times and left %d artifact paths, want one attempt and an empty store", staged, len(tree))
	}
	afterRefusal := f.snapshot(t)
	stored, ok := afterRefusal.Projection.Receipt(refusal.ActorID, refusal.ProposalID)
	if !ok || !reflect.DeepEqual(stored, refusal) {
		t.Errorf("durable receipt = %+v, want %+v", stored, refusal)
	}
	if _, exists := afterRefusal.Projection.Record(decisionFixtureResult); exists {
		t.Error("stale proposal applied its fixture event")
	}

	beforeFresh := extractions
	fresh := f.send(t, f.owner, probe)
	if extractions != beforeFresh {
		t.Errorf("current-head proposal invoked the collection extractor %d times, want zero", extractions-beforeFresh)
	}
	f.events(t, afterRefusal.Revision, fresh, startSetEvent, "ProposalReceipted")
	wantDecisionArtifact(t, f, payload)
	result, ok := f.snapshot(t).Projection.Record(decisionFixtureResult)
	if !ok || result.Changed != afterRefusal.Revision+1 || result.Fields["target"] != artifacts.Digest(payload) {
		t.Errorf("fresh proposal projected %+v, want the published artifact reference", result)
	}
}

func TestAC3_DecisionCollectionFamilyVisitsCommittedSuffixOnce(t *testing.T) {
	defer guardReadOrder(t)

	for _, keyCount := range []int{128, 256} {
		t.Run(fmt.Sprintf("%d_keys", keyCount), func(t *testing.T) {
			defer guardReadOrder(t)

			f := newStartFixture(t, registerStartReducer)
			writeHistory := f.register(t, startOperator{name: "test.decision-collection-history", apply: func(state gate.Tentative, _ map[string]any, _ *gate.ReadSet) gate.Outcome {
				events := make([]codec.EventSpec, keyCount)
				for i := range events {
					events[i] = codec.EventSpec{Type: startSetEvent, EventVersion: 1, Data: map[string]any{
						"id": decisionFixtureRecord, "commitment": state.Commitment, "target": int64(i),
					}}
				}
				return gate.Outcome{Events: events}
			}})
			base := f.snapshot(t).Revision
			head := f.send(t, f.owner, writeHistory).Revision
			suffixEvents := int64(keyCount + 1) // Domain events and their proposal receipt.
			if head != base+suffixEvents {
				t.Fatalf("committed suffix has %d events, want %d", head-base, suffixEvents)
			}

			keys := make([]string, keyCount)
			for i := range keys {
				keys[i] = fmt.Sprintf("fixture:incoming:%03d", i)
			}
			first, shared, last := keys[0], keys[keyCount/2], keys[keyCount-1]
			var visited []int64
			family := gate.NewCollectionFamily(func(event codec.Event) []string {
				visited = append(visited, event.Revision)
				if event.Type != startSetEvent {
					return nil
				}
				index := event.Data["target"].(int64)
				unread := fmt.Sprintf("fixture:unread:%03d", index)
				switch index {
				case 0:
					return []string{last, unread, shared, first, shared}
				case int64(keyCount - 1):
					return []string{unread, first, first, unread}
				default:
					return []string{unread}
				}
			})

			registerReader := func(name string, declared []string) map[string]any {
				return f.register(t, startOperator{name: name, apply: func(_ gate.Tentative, _ map[string]any, reads *gate.ReadSet) gate.Outcome {
					reads.Collection(family, declared...)
					reads.Collection(family, declared[0], shared)
					return gate.Outcome{}
				}})
			}
			left := registerReader("test.decision-collection-left", keys[:keyCount/2])
			right := registerReader("test.decision-collection-right", keys[keyCount/2:])

			refusal := f.admit(t, f.owner, f.proposal(t, base, left, right))
			wantReadOrderRejection(t, refusal, "stale_base", map[string]any{"conflicts": []any{
				map[string]any{"key": first, "changed": head - 1},
				map[string]any{"key": shared, "changed": base + 1},
				map[string]any{"key": last, "changed": base + 1},
			}})
			f.events(t, head, refusal, "ProposalReceipted")

			if int64(len(visited)) != suffixEvents {
				t.Fatalf("family extractor ran %d times for %d keys, want %d", len(visited), keyCount, suffixEvents)
			}
			for i, revision := range visited {
				if want := base + int64(i) + 1; revision != want {
					t.Fatalf("extraction %d saw revision %d, want %d", i+1, revision, want)
				}
			}
		})
	}
}
