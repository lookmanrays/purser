package effect_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/ops/effect"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/testvectors"
)

type intentCase struct {
	Name       string
	Intent     json.RawMessage
	Valid      bool
	Digest     string
	ReceiptRef string `json:"receipt_ref"`
}

type policyFixture struct {
	Intents       []intentCase
	HashViolation struct {
		Generation int64
	} `json:"hash_violation"`
	Observations struct {
		Effect  json.RawMessage
		Attempt string
		Cases   []struct {
			Name     string
			Report   json.RawMessage
			Observes bool
		}
	}
}

type eventFixture struct {
	Type         string
	EventVersion int64 `json:"event_version"`
	Revision     int64
	BatchStart   int64 `json:"batch_start"`
	BatchSize    int64 `json:"batch_size"`
	Data         json.RawMessage
}

type eventCase struct {
	Name       string
	Before     json.RawMessage
	Event      eventFixture
	Want       json.RawMessage
	Changed    []string
	Violations []struct {
		Name   string
		Data   json.RawMessage
		Record *struct {
			ID          string
			Replacement json.RawMessage
		}
		Want struct {
			Code     string
			Revision int64
		}
	}
}

type reducerFixture struct {
	Cases []eventCase
}

func TestAC1_TraceIntentDigestAndReceiptRef(t *testing.T) {
	defer guard(t)
	trace := testvectors.Lifecycle().ImmutableEffect
	t.Run("intent digest", func(t *testing.T) {
		defer guard(t)
		got, err := effect.IntentDigest(trace["intent"].(map[string]any))
		if err != nil || got != trace["intent_digest"] {
			t.Fatalf("IntentDigest = %q, %v; want %q", got, err, trace["intent_digest"])
		}
	})
	t.Run("protected receipt ref", func(t *testing.T) {
		defer guard(t)
		if got := effect.ReceiptRef(trace["intent_digest"].(string)); got != trace["protected_receipt_ref"] {
			t.Fatalf("ReceiptRef = %q; want %q", got, trace["protected_receipt_ref"])
		}
	})
}

func TestAC1_IntentDigestParity(t *testing.T) {
	defer guard(t)
	fixture := loadFixture[policyFixture](t, "policy.json")
	for _, tc := range fixture.Intents {
		t.Run(tc.Name, func(t *testing.T) {
			defer guard(t)
			decoded, err := codec.Decode(tc.Intent)
			if err != nil {
				t.Fatalf("decode fixture intent: %v", err)
			}
			intent, ok := decoded.(map[string]any)
			if !ok {
				return // ValidIntent tests non-object inputs; IntentDigest takes a map.
			}
			got, err := effect.IntentDigest(intent)
			if err != nil || got != tc.Digest {
				t.Fatalf("IntentDigest = %q, %v; want %q", got, err, tc.Digest)
			}
			if ref := effect.ReceiptRef(got); ref != tc.ReceiptRef {
				t.Fatalf("ReceiptRef = %q; want %q", ref, tc.ReceiptRef)
			}
		})
	}
	t.Run("reject-overflow", func(t *testing.T) {
		defer guard(t)
		intent := fixtureObject(t, fixture.Intents[0].Intent)
		intent["generation"] = fixture.HashViolation.Generation
		if _, err := effect.IntentDigest(intent); err == nil {
			t.Error("IntentDigest accepted an integer outside the canonical wire range")
		}
	})
}

func TestAC2_EffectReducersMatchReference(t *testing.T) {
	defer guard(t)
	fixture := loadFixture[reducerFixture](t, "reducers.json")
	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			defer guard(t)
			before := fixtureProjection(t, fixtureObject(t, tc.Before))
			want := fixtureObject(t, tc.Want)
			e := tc.Event.decode(t)
			after, changes, err := effectRegistry(t).Apply(before, e)
			if err != nil {
				t.Fatal(err)
			}
			checkProjection(t, after, want)
			checkProjection(t, before, fixtureObject(t, tc.Before))
			changed := slices.Clone(changes.Records)
			slices.Sort(changed)
			if !slices.Equal(changed, tc.Changed) {
				t.Errorf("changed records = %v; want %v", changed, tc.Changed)
			}
			if len(changes.Receipts)+len(changes.Edges)+len(changes.Removed) != 0 {
				t.Errorf("effect event reported changes outside records: %+v", changes)
			}
		})
	}
}

func TestAC3_EffectReducerViolationsCarryEventRevision(t *testing.T) {
	defer guard(t)
	fixture := loadFixture[reducerFixture](t, "reducers.json")
	for _, tc := range fixture.Cases {
		for _, bad := range tc.Violations {
			t.Run(tc.Name+"/"+bad.Name, func(t *testing.T) {
				defer guard(t)
				fields := fixtureObject(t, tc.Before)
				if bad.Record != nil {
					rows := fields["records"].([]any)
					rows = slices.DeleteFunc(rows, func(v any) bool {
						return v.(map[string]any)["id"] == bad.Record.ID
					})
					if !bytes.Equal(bad.Record.Replacement, []byte("null")) {
						rows = append(rows, fixtureObject(t, bad.Record.Replacement))
					}
					fields["records"] = rows
				}
				e := tc.Event
				if bad.Data != nil {
					e.Data = bad.Data
				}
				before := fixtureProjection(t, fields)
				event := e.decode(t)
				_, _, err := effectRegistry(t).Apply(before, event)
				checkError(t, err, bad.Want.Code, bad.Want.Revision)
			})
		}
	}
}

func TestAC4_IntentAndObservationMatchReference(t *testing.T) {
	defer guard(t)
	fixture := loadFixture[policyFixture](t, "policy.json")
	for _, tc := range fixture.Intents {
		t.Run("intent/"+tc.Name, func(t *testing.T) {
			defer guard(t)
			v, err := codec.Decode(tc.Intent)
			if err != nil {
				t.Fatalf("decode fixture intent: %v", err)
			}
			if got := effect.ValidIntent(v); got != tc.Valid {
				t.Errorf("ValidIntent = %v; want %v", got, tc.Valid)
			}
		})
	}
	for _, tc := range fixture.Observations.Cases {
		t.Run("observation/"+tc.Name, func(t *testing.T) {
			defer guard(t)
			report := fixtureObservation(t, tc.Report)
			fields := fixtureObject(t, fixture.Observations.Effect)
			if got := effect.Observes(report, fields, fixture.Observations.Attempt); got != tc.Observes {
				t.Errorf("Observes = %v; want %v", got, tc.Observes)
			}
		})
	}
}

func guard(t *testing.T) {
	if r := recover(); r != nil {
		t.Fatalf("panic: %v", r)
	}
}

func loadFixture[T any](t *testing.T, name string) T {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "events", name))
	if err != nil {
		t.Fatal(err)
	}
	var fixture T
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func fixtureObject(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	obj, err := codec.DecodeObject(raw)
	if err != nil {
		t.Fatalf("decode fixture object: %v", err)
	}
	return obj
}

func effectRegistry(t *testing.T) *projection.Registry {
	t.Helper()
	reg := projection.NewRegistry()
	if err := effect.RegisterEvents(reg); err != nil {
		t.Fatalf("RegisterEvents: %v", err)
	}
	return reg
}

func (e eventFixture) decode(t *testing.T) codec.Event {
	t.Helper()
	var data map[string]any
	if !bytes.Equal(e.Data, []byte("null")) {
		data = fixtureObject(t, e.Data)
	}
	return codec.Event{
		Type: e.Type, EventVersion: e.EventVersion, Revision: e.Revision,
		BatchStart: e.BatchStart, BatchSize: e.BatchSize, Data: data,
	}
}

func fixtureProjection(t *testing.T, fields map[string]any) projection.Projection {
	t.Helper()
	p, err := projection.FromMap(fields)
	if err != nil {
		t.Fatalf("invalid fixture projection: %v", err)
	}
	return p
}

func checkProjection(t *testing.T, got projection.Projection, want map[string]any) {
	t.Helper()
	wantBytes, err := codec.Encode(want)
	if err != nil {
		t.Fatalf("encode fixture projection: %v", err)
	}
	gotBytes, err := codec.Encode(got.Map())
	if err != nil {
		t.Fatalf("encode actual projection: %v", err)
	}
	if !bytes.Equal(gotBytes, wantBytes) {
		t.Errorf("projection differs from reference:\n got %s\nwant %s", gotBytes, wantBytes)
	}
}

func checkError(t *testing.T, err error, code string, revision int64) {
	t.Helper()
	var failure *codec.Error
	if !errors.As(err, &failure) || failure.Code != code || failure.Revision != revision {
		t.Errorf("error = %v; want code %q at revision %d", err, code, revision)
	}
}

func fixtureObservation(t *testing.T, raw json.RawMessage) gate.GitObservation {
	t.Helper()
	var report struct {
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
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatalf("decode Git report fixture: %v", err)
	}
	return gate.GitObservation(report)
}
