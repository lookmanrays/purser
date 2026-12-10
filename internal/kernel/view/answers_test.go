package view_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/view"
	"github.com/lookmanrays/purser/internal/testvectors"
)

type answersCase struct {
	Name         string                     `json:"name"`
	Scenario     string                     `json:"scenario"`
	Revision     int64                      `json:"revision"`
	At           string                     `json:"at"`
	Projection   json.RawMessage            `json:"projection"`
	Answers      json.RawMessage            `json:"answers"`
	Capabilities map[string][]capabilityRow `json:"capabilities"`
}

type capabilityRow struct {
	Grant              string   `json:"grant"`
	Slot               string   `json:"slot"`
	Capability         string   `json:"capability"`
	Repository         string   `json:"repository"`
	RepositoryInstance string   `json:"repository_instance"`
	Resource           string   `json:"resource"`
	Paths              []string `json:"paths"`
	ExpiresAt          string   `json:"expires_at"`
}

type effectCase struct {
	Name          string                     `json:"name"`
	At            string                     `json:"at"`
	Records       map[string]json.RawMessage `json:"records"`
	ExtraEdges    []json.RawMessage          `json:"extra_edges"`
	Effect        json.RawMessage            `json:"effect"`
	LiveAuthority string                     `json:"live_authority"`
	Dispatchable  *string                    `json:"dispatchable"`
	Attempts      []string                   `json:"attempts"`
}

type effectFixture struct {
	Projection  json.RawMessage `json:"projection"`
	Dispatch    []effectCase    `json:"dispatch"`
	RefAttempts []effectCase    `json:"ref_attempts"`
	GrantState  []struct {
		Name  string          `json:"name"`
		At    string          `json:"at"`
		Grant json.RawMessage `json:"grant"`
		Want  string          `json:"want"`
	} `json:"grant_state"`
	Unresolved []struct {
		State string `json:"state"`
		Want  bool   `json:"want"`
	} `json:"unresolved"`
}

func TestAC1_AnswersMatchLegacyCommitments(t *testing.T) {
	defer guard(t)
	wire := testvectors.Wire()
	checkpoints := make(map[int64]projection.Projection)
	p := projection.Empty()
	registry := projection.Base()
	for _, fields := range wire.Events {
		raw, err := codec.Encode(fields)
		if err != nil {
			t.Fatal(err)
		}
		event, err := codec.ParseEvent(raw)
		if err != nil {
			t.Fatal(err)
		}
		p, _, err = registry.Apply(p, event)
		if err != nil {
			t.Fatalf("fold wire event at revision %d: %v", event.Revision, err)
		}
		if event.Revision == event.BatchStart+event.BatchSize-1 {
			checkpoints[event.Revision] = p
		}
	}
	for _, status := range wire.Expected.StatusByRevision {
		revision := status["revision"].(int64)
		t.Run(fmt.Sprint(revision), func(t *testing.T) {
			defer guard(t)
			p, ok := checkpoints[revision]
			if !ok {
				t.Fatalf("wire checkpoint %d is missing", revision)
			}
			at := answerTime(t, status["as_of"].(string))
			want := status["answers"].(map[string]any)["q01"]
			requireAnswerValue(t, view.New(p).Answers(at)["q01"], want)
		})
	}
}

func TestAC2_AnswersFrontierAndCapabilitiesMatchReference(t *testing.T) {
	defer guard(t)
	t.Run("lifecycle", func(t *testing.T) {
		defer guard(t)
		cases := readAnswerCases(t, "lifecycle.jsonl")
		trace := testvectors.Lifecycle().Steps
		if len(cases) != len(trace) {
			t.Fatalf("lifecycle checkpoints = %d, want %d", len(cases), len(trace))
		}
		for i, tc := range cases {
			t.Run(tc.Name, func(t *testing.T) {
				defer guard(t)
				if tc.Name != trace[i]["point"] {
					t.Fatalf("lifecycle checkpoint = %q, want %q", tc.Name, trace[i]["point"])
				}
				p := answerProjection(t, decodeObject(t, tc.Projection))
				assertReferenceAnswers(t, p, tc)
			})
		}
	})
	t.Run("legacy status", func(t *testing.T) {
		defer guard(t)
		cases := readAnswerCases(t, "legacy.jsonl")
		checkpoints := testvectors.LegacyStatus()
		if len(cases) != len(checkpoints) {
			t.Fatalf("legacy status checkpoints = %d, want %d", len(cases), len(checkpoints))
		}
		for i, tc := range cases {
			t.Run(fmt.Sprint(tc.Revision), func(t *testing.T) {
				defer guard(t)
				checkpoint := checkpoints[i]
				if tc.Revision != checkpoint.Revision || tc.At != checkpoint.AsOf {
					t.Fatalf("expected legacy status checkpoint %d at %s", checkpoint.Revision, checkpoint.AsOf)
				}
				p := answerProjection(t, decodeObject(t, tc.Projection))
				assertReferenceAnswers(t, p, tc)
			})
		}
	})

	goldenCases := make(map[string][]answersCase)
	for _, tc := range readAnswerCases(t, "golden.jsonl") {
		goldenCases[tc.Scenario] = append(goldenCases[tc.Scenario], tc)
	}
	for _, name := range testvectors.GoldenNames() {
		if !strings.HasPrefix(name, "test_effects.") {
			continue
		}
		t.Run(name, func(t *testing.T) {
			defer guard(t)
			golden := testvectors.Golden(name)
			times := make(map[int64]string, len(golden.Events))
			for _, event := range golden.Events {
				times[event.Revision] = event.At
			}
			snapshots := make(map[int64]map[string]any, len(golden.Snapshots))
			for _, snapshot := range golden.Snapshots {
				snapshots[snapshot.Revision] = snapshot.Projection
			}
			found := make(map[int64]bool, len(snapshots))
			for _, tc := range goldenCases[name] {
				if tc.At == times[tc.Revision] {
					found[tc.Revision] = true
				}
				t.Run(fmt.Sprintf("%d_%s", tc.Revision, tc.At), func(t *testing.T) {
					defer guard(t)
					p := answerProjection(t, snapshots[tc.Revision])
					assertReferenceAnswers(t, p, tc)
				})
			}
			for _, revision := range slices.Sorted(maps.Keys(snapshots)) {
				if !found[revision] {
					t.Errorf("reference answer at batch time is missing for revision %d", revision)
				}
			}
		})
		delete(goldenCases, name)
	}
	if len(goldenCases) != 0 {
		t.Errorf("reference answers name unknown scenarios: %v", slices.Sorted(maps.Keys(goldenCases)))
	}
}

func TestAC3_GrantStateExclusiveExpiryAndRevocation(t *testing.T) {
	defer guard(t)
	for _, tc := range readEffectFixture(t).GrantState {
		t.Run(tc.Name, func(t *testing.T) {
			defer guard(t)
			grant := decodeObject(t, tc.Grant)
			at := answerTime(t, tc.At)
			if got := view.GrantState(grant, at); got != tc.Want {
				t.Errorf("GrantState = %q, want %q", got, tc.Want)
			}
		})
	}
}

func TestAC4_DispatchableReferenceRefusals(t *testing.T) {
	defer guard(t)
	f := readEffectFixture(t)
	for _, tc := range f.Dispatch {
		if tc.Dispatchable == nil {
			continue
		}
		t.Run(tc.Name, func(t *testing.T) {
			defer guard(t)
			p := effectProjection(t, f.Projection, tc)
			effect := decodeObject(t, tc.Effect)
			at := answerTime(t, tc.At)
			if got := view.New(p).Dispatchable(effect, at); got != *tc.Dispatchable {
				t.Errorf("Dispatchable = %q, want %q", got, *tc.Dispatchable)
			}
		})
	}
}

func TestAC4_LiveAuthorityReferenceCheckOrder(t *testing.T) {
	defer guard(t)
	f := readEffectFixture(t)
	for _, tc := range f.Dispatch {
		t.Run(tc.Name, func(t *testing.T) {
			defer guard(t)
			p := effectProjection(t, f.Projection, tc)
			effect := decodeObject(t, tc.Effect)
			var measured struct {
				RepositoryInstance string   `json:"repository_instance"`
				ChangedPaths       []string `json:"changed_paths"`
			}
			if err := json.Unmarshal(tc.Effect, &measured); err != nil {
				t.Fatal(err)
			}
			at := answerTime(t, tc.At)
			intent := effect["intent"].(map[string]any)
			got := view.New(p).LiveAuthority(intent, measured.RepositoryInstance, measured.ChangedPaths, at)
			if got != tc.LiveAuthority {
				t.Errorf("LiveAuthority = %q, want %q", got, tc.LiveAuthority)
			}
		})
	}
}

func TestAC4_UnresolvedAttemptStates(t *testing.T) {
	defer guard(t)
	for _, tc := range readEffectFixture(t).Unresolved {
		t.Run(tc.State, func(t *testing.T) {
			defer guard(t)
			if got := view.Unresolved(tc.State); got != tc.Want {
				t.Errorf("Unresolved(%q) = %t, want %t", tc.State, got, tc.Want)
			}
		})
	}
}

func TestAC5_RefAttemptsMatchAcrossCommitments(t *testing.T) {
	defer guard(t)
	f := readEffectFixture(t)
	for _, tc := range f.RefAttempts {
		t.Run(tc.Name, func(t *testing.T) {
			defer guard(t)
			p := effectProjection(t, f.Projection, tc)
			effect := decodeObject(t, tc.Effect)
			want := make(map[string]projection.Record, len(tc.Attempts))
			for _, id := range tc.Attempts {
				attempt, ok := p.Record(id)
				if !ok {
					t.Fatalf("reference attempt %q is missing from projection", id)
				}
				want[id] = attempt
			}
			for _, got := range view.New(p).RefAttempts(effect) {
				expected, ok := want[got.ID]
				if !ok || !reflect.DeepEqual(got, expected) {
					t.Errorf("unexpected attempt %#v", got)
				}
				delete(want, got.ID)
			}
			if len(want) != 0 {
				t.Errorf("missing reference attempts %v", slices.Sorted(maps.Keys(want)))
			}
		})
	}
}

func readAnswerFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/answers/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func readAnswerCases(t *testing.T, name string) []answersCase {
	t.Helper()
	header, body, ok := bytes.Cut(readAnswerFixture(t, name), []byte("\n"))
	if !ok || !bytes.Contains(header, []byte(`"_comment"`)) {
		t.Fatalf("%s is missing its fixture source comment", name)
	}
	var cases []answersCase
	for i, line := range bytes.Split(bytes.TrimSuffix(body, []byte("\n")), []byte("\n")) {
		var tc answersCase
		if err := json.Unmarshal(line, &tc); err != nil {
			t.Fatalf("%s:%d: %v", name, i+2, err)
		}
		cases = append(cases, tc)
	}
	return cases
}

func readEffectFixture(t *testing.T) effectFixture {
	t.Helper()
	var f effectFixture
	if err := json.Unmarshal(readAnswerFixture(t, "predicates.json"), &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func answerTime(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := codec.ParseTime(s)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func answerProjection(t *testing.T, m map[string]any) projection.Projection {
	t.Helper()
	p, err := projection.FromMap(m)
	if err != nil {
		t.Fatalf("parse projection fixture: %v", err)
	}
	return p
}

func effectProjection(t *testing.T, base json.RawMessage, tc effectCase) projection.Projection {
	t.Helper()
	input := decodeObject(t, base)
	records := make(map[string]any)
	for _, row := range input["records"].([]any) {
		records[row.(map[string]any)["id"].(string)] = row
	}
	for id, change := range tc.Records {
		if bytes.Equal(change, []byte("null")) {
			delete(records, id)
			continue
		}
		row := decodeObject(t, change)
		if row["id"] != id {
			t.Fatalf("record patch %q has ID %q", id, row["id"])
		}
		records[id] = row
	}
	input["records"] = slices.Collect(maps.Values(records))
	edges := input["edges"].([]any)
	for _, edge := range tc.ExtraEdges {
		edges = append(edges, decodeObject(t, edge))
	}
	input["edges"] = edges
	return answerProjection(t, input)
}

func assertReferenceAnswers(t *testing.T, p projection.Projection, tc answersCase) {
	t.Helper()
	at := answerTime(t, tc.At)
	want := decodeObject(t, tc.Answers)
	frontierRows := want["q10"].([]any)
	frontier := make([]view.FrontierItem, 0, len(frontierRows))
	for _, row := range frontierRows {
		fields := row.(map[string]any)
		frontier = append(frontier, view.FrontierItem{Action: fields["action"].(string), Subject: fields["subject"].(string)})
	}
	work := p.ByKind("WorkItem")
	if len(work) != len(tc.Capabilities) {
		t.Fatalf("capability fixture covers %d work items, want %d", len(tc.Capabilities), len(work))
	}
	for _, row := range work {
		if _, ok := tc.Capabilities[row.ID]; !ok {
			t.Fatalf("capability fixture is missing work %q", row.ID)
		}
	}

	v := view.New(p)
	requireAnswerValue(t, v.Answers(at), want)
	if got := v.Frontier(at); !slices.Equal(got, frontier) {
		t.Errorf("Frontier = %#v, want %#v", got, frontier)
	}
	for _, row := range work {
		expected := tc.Capabilities[row.ID]
		want := make([]view.Capability, 0, len(expected))
		for _, grant := range expected {
			want = append(want, view.Capability(grant))
		}
		got := v.Capabilities(row.ID, at)
		if !slices.EqualFunc(got, want, func(a, b view.Capability) bool { return reflect.DeepEqual(a, b) }) {
			t.Errorf("Capabilities(%q) = %#v, want %#v", row.ID, got, want)
		}
	}
}

func requireAnswerValue(t *testing.T, got, want any) {
	t.Helper()
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	// Compare JSON structure while accepting equivalent Go representations of
	// rows and preserving exact integer values and array order.
	actual, err := codec.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(actual, want) {
		expected, err := codec.Encode(want)
		if err != nil {
			t.Fatal(err)
		}
		t.Errorf("answers = %s\nwant    = %s", raw, expected)
	}
}
