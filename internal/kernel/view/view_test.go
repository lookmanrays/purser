package view_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/view"
	"github.com/lookmanrays/purser/internal/testvectors"
)

type viewFixture struct {
	Projection  json.RawMessage     `json:"projection"`
	Cases       map[string]viewCase `json:"cases"`
	UnknownWork string              `json:"unknown_work"`
}

type viewCase struct {
	Work      string          `json:"work"`
	Changes   json.RawMessage `json:"changes"`
	Basis     json.RawMessage `json:"basis"`
	Outcome   string          `json:"outcome"`
	Reasons   []view.Reason   `json:"reasons"`
	Closed    bool            `json:"closed"`
	Reads     []string        `json:"reads"`
	Artifacts []string        `json:"artifacts"`
}

func guard(t *testing.T) {
	if r := recover(); r != nil {
		t.Fatalf("panic: %v", r)
	}
}

func loadViewFixture(t *testing.T) (viewFixture, projection.Projection, time.Time) {
	t.Helper()
	raw, err := os.ReadFile("testdata/view/parity.json")
	if err != nil {
		t.Fatal(err)
	}
	var f viewFixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	p, err := projection.FromMap(decodeObject(t, f.Projection))
	if err != nil {
		t.Fatal(err)
	}
	at, err := codec.ParseTime(testvectors.Wire().ClockByBatch[2])
	if err != nil {
		t.Fatal(err)
	}
	return f, p, at
}

func decodeObject(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	obj, err := codec.DecodeObject(raw)
	if err != nil {
		t.Fatal(err)
	}
	return obj
}

func TestAC1_OutcomeVectorBasesAndDigests(t *testing.T) {
	defer guard(t)
	f, p, at := loadViewFixture(t)
	for _, vector := range testvectors.Lifecycle().OutcomeVectors {
		basis := vector["basis"].(map[string]any)
		id := basis["work"].(string)
		t.Run(id, func(t *testing.T) {
			defer guard(t)
			v := view.New(p)
			if v.Graph() == nil {
				t.Fatal("view has no support graph")
			}
			got := requireBasis(t, v, id, basis)
			want := vector["digest"].(string)
			if hash, err := codec.Hash(codec.TagOutcome, got); err != nil || hash != want {
				t.Errorf("hash of basis = %q, %v, want %q", hash, err, want)
			}
			if digest, err := v.Outcome(id); err != nil || digest != want {
				t.Errorf("Outcome = %q, %v, want %q", digest, err, want)
			}
		})
	}
	runViewCases(t, f, p, at, "root_awaiting_acceptance", "invalidated_support", "unresolved_effect")
	t.Run("unknown_work", func(t *testing.T) {
		defer guard(t)
		_, err := view.New(p).Outcome(f.UnknownWork)
		var typed *codec.Error
		if !errors.As(err, &typed) || typed.Code != "not_found" {
			t.Fatalf("unknown Outcome error = %v, want not_found", err)
		}
	})
}

func TestAC2_CoverageWitnesses(t *testing.T) {
	defer guard(t)
	f, p, at := loadViewFixture(t)
	runViewCases(t, f, p, at,
		"all", "any", "k_of_n", "all_with_stale_child", "any_with_stale_child", "k_of_n_with_stale_child")
}

func TestAC3_VerdictAndWaiverEligibility(t *testing.T) {
	defer guard(t)
	f, p, at := loadViewFixture(t)
	runViewCases(t, f, p, at,
		"failed", "inconclusive", "mixed_fail_and_pass", "mixed_inconclusive_and_pass",
		"fresh_pass_after_fail", "fresh_pass_after_inconclusive", "matching_waiver",
		"waiver_for_another_result", "waiver_for_another_version")
}

func runViewCases(t *testing.T, f viewFixture, base projection.Projection, at time.Time, names ...string) {
	t.Helper()
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			defer guard(t)
			tc, ok := f.Cases[name]
			if !ok {
				t.Fatalf("missing reference case %q", name)
			}
			p := base
			p.Records = slices.Clone(base.Records)
			for id, fields := range decodeObject(t, tc.Changes) {
				index := slices.IndexFunc(p.Records, func(row projection.Record) bool { return row.ID == id })
				if index < 0 {
					t.Fatalf("missing record %q for scenario overlay", id)
				}
				p.Records[index].Fields = maps.Clone(p.Records[index].Fields)
				maps.Copy(p.Records[index].Fields, fields.(map[string]any))
			}
			v := view.New(p)
			requireBasis(t, v, tc.Work, decodeObject(t, tc.Basis))
			eligible := tc.Outcome != ""
			gotEligible, blocking := v.Closable(tc.Work, at)
			if gotEligible != eligible {
				t.Errorf("Closable(%s) = %v, want %v", tc.Work, gotEligible, eligible)
			}
			if got, err := v.Outcome(tc.Work); got != tc.Outcome || eligible && err != nil {
				t.Errorf("Outcome(%s) = %q, %v, want %q", tc.Work, got, err, tc.Outcome)
			}
			if got := v.Closed(tc.Work); got != tc.Closed {
				t.Errorf("Closed(%s) = %v, want %v", tc.Work, got, tc.Closed)
			}
			if !eligible && !equalReasons(blocking, tc.Reasons) {
				t.Errorf("Closable(%s) reasons = %+v, want %+v", tc.Work, blocking, tc.Reasons)
			}
			if got := v.Reasons(tc.Work, at); !equalReasons(got, tc.Reasons) {
				t.Errorf("Reasons(%s) = %+v, want %+v", tc.Work, got, tc.Reasons)
			}
			if got := v.Reads(tc.Work); !slices.Equal(got, tc.Reads) {
				t.Errorf("Reads(%s) = %v, want %v", tc.Work, got, tc.Reads)
			}
			if eligible {
				got := v.Artifacts(tc.Work)
				if !slices.Equal(got, tc.Artifacts) {
					t.Errorf("Artifacts(%s) = %v, want %v", tc.Work, got, tc.Artifacts)
				}
			}
		})
	}
}

func equalReasons(a, b []view.Reason) bool {
	return slices.EqualFunc(a, b, func(a, b view.Reason) bool {
		return a.Code == b.Code && slices.Equal(a.Refs, b.Refs)
	})
}

func requireBasis(t *testing.T, v *view.View, id string, want map[string]any) map[string]any {
	t.Helper()
	basis, err := v.Basis(id)
	if err != nil {
		t.Fatalf("Basis(%s): %v", id, err)
	}
	got := map[string]any(basis)
	gotBytes, err := codec.Encode(got)
	if err != nil {
		t.Fatalf("encode Basis(%s): %v", id, err)
	}
	wantBytes, err := codec.Encode(want)
	if err != nil {
		t.Fatalf("encode reference Basis(%s): %v", id, err)
	}
	if !bytes.Equal(gotBytes, wantBytes) {
		t.Errorf("Basis(%s) = %s, want %s", id, gotBytes, wantBytes)
	}
	return got
}
