package impact

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/testvectors"
)

func guard(t *testing.T) {
	t.Helper()
	if r := recover(); r != nil {
		t.Fatalf("panic: %v", r)
	}
}

type parityDecision struct {
	ID       string   `json:"id"`
	Revision int64    `json:"revision"`
	Choice   string   `json:"choice"`
	Support  []string `json:"support"`
}

type parityTransition struct {
	ID         string            `json:"id"`
	Commitment string            `json:"commitment"`
	State      string            `json:"state"`
	Generation int64             `json:"generation"`
	Supports   map[string]string `json:"supports"`
	Causes     []string          `json:"causes"`
}

type parityIssue struct {
	Code string   `json:"code"`
	Refs []string `json:"refs"`
}

type parityEdge struct {
	Kind   string `json:"kind"`
	FromID string `json:"from_id"`
	ToID   string `json:"to_id"`
}

type parityWork struct {
	Incoming        []string          `json:"incoming"`
	Outgoing        []string          `json:"outgoing"`
	Supports        []string          `json:"supports"`
	Decisions       []parityDecision  `json:"decisions"`
	WorkOutcomes    map[string]string `json:"work_outcomes"`
	Acquired        map[string]string `json:"acquired"`
	ChangedOutcomes []string          `json:"changed_outcomes"`
	Transition      *parityTransition `json:"transition"`
	IssuesFalse     []parityIssue     `json:"issues_false"`
	IssuesTrue      []parityIssue     `json:"issues_true"`
	EdgesFor        []parityEdge      `json:"edges_for"`
}

type paritySnapshot struct {
	Scenario    string                `json:"scenario"`
	Revision    int64                 `json:"revision"`
	Assumptions map[string][]string   `json:"assumptions"`
	Works       map[string]parityWork `json:"works"`
}

type parityFile struct {
	Snapshots []paritySnapshot `json:"snapshots"`
}

type syntheticCase struct {
	Name       string
	AC         string
	Projection projection.Projection
	Affected   map[string][]string
	Works      map[string]parityWork
}

func loadGoldenParity(t *testing.T) []paritySnapshot {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "parity.json"))
	if err != nil {
		t.Fatalf("read testdata/parity.json: %v", err)
	}
	var pf parityFile
	if err := json.Unmarshal(raw, &pf); err != nil {
		t.Fatalf("decode testdata/parity.json: %v", err)
	}
	if len(pf.Snapshots) == 0 {
		t.Fatal("testdata/parity.json has no snapshots")
	}
	return pf.Snapshots
}

func loadSyntheticParity(t *testing.T) []syntheticCase {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "synthetic_parity.json"))
	if err != nil {
		t.Fatalf("read testdata/synthetic_parity.json: %v", err)
	}
	root, err := codec.DecodeObject(raw)
	if err != nil {
		t.Fatalf("codec.DecodeObject(synthetic_parity.json): %v", err)
	}
	rawCases, ok := root["cases"].([]any)
	if !ok || len(rawCases) == 0 {
		t.Fatal("synthetic_parity.json has no cases")
	}
	cases := make([]syntheticCase, 0, len(rawCases))
	for _, item := range rawCases {
		m, ok := item.(map[string]any)
		if !ok {
			t.Fatal("synthetic case is not an object")
		}
		projMap, ok := m["projection"].(map[string]any)
		if !ok {
			t.Fatal("synthetic case projection is not an object")
		}
		p, err := projection.FromMap(projMap)
		if err != nil {
			t.Fatalf("projection.FromMap(%v): %v", m["name"], err)
		}
		var typed struct {
			Name     string                `json:"name"`
			AC       string                `json:"ac"`
			Affected map[string][]string   `json:"affected"`
			Works    map[string]parityWork `json:"works"`
		}
		enc, err := json.Marshal(item)
		if err != nil {
			t.Fatalf("marshal synthetic case: %v", err)
		}
		if err := json.Unmarshal(enc, &typed); err != nil {
			t.Fatalf("unmarshal synthetic case %v: %v", m["name"], err)
		}
		cases = append(cases, syntheticCase{
			Name:       typed.Name,
			AC:         typed.AC,
			Projection: p,
			Affected:   typed.Affected,
			Works:      typed.Works,
		})
	}
	return cases
}

func assertDecisionsEqual(t *testing.T, ctx string, got []Decision, want []parityDecision) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s Decisions len = %d, want %d (got=%+v want=%+v)", ctx, len(got), len(want), got, want)
	}
	for i := range want {
		if got[i].ID != want[i].ID || got[i].Revision != want[i].Revision || got[i].Choice != want[i].Choice || !slices.Equal(got[i].Support, want[i].Support) {
			t.Fatalf("%s Decisions[%d] = %+v, want %+v", ctx, i, got[i], want[i])
		}
	}
}

func assertIssuesEqual(t *testing.T, ctx string, got []Issue, want []parityIssue) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s Issues len = %d, want %d (got=%+v want=%+v)", ctx, len(got), len(want), got, want)
	}
	for i := range want {
		if got[i].Code != want[i].Code || !slices.Equal(got[i].Refs, want[i].Refs) {
			t.Fatalf("%s Issues[%d] = %+v, want %+v", ctx, i, got[i], want[i])
		}
	}
}

func assertTransitionEqual(t *testing.T, ctx string, got *Transition, want *parityTransition) {
	t.Helper()
	if want == nil {
		if got != nil {
			t.Fatalf("%s Transition = %+v, want nil", ctx, got)
		}
		return
	}
	if got == nil {
		t.Fatalf("%s Transition = nil, want %+v", ctx, want)
	}
	if got.ID != want.ID || got.Commitment != want.Commitment || got.State != want.State ||
		got.Generation != want.Generation || !maps.Equal(got.Supports, want.Supports) || !slices.Equal(got.Causes, want.Causes) {
		t.Fatalf("%s Transition = %+v, want %+v", ctx, got, want)
	}
}

func assertEdgesEqual(t *testing.T, ctx string, got []projection.Edge, want []parityEdge) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s EdgesFor len = %d, want %d (got=%+v want=%+v)", ctx, len(got), len(want), got, want)
	}
	for i := range want {
		if got[i].Kind != want[i].Kind || got[i].FromID != want[i].FromID || got[i].ToID != want[i].ToID {
			t.Fatalf("%s EdgesFor[%d] = %+v, want %+v", ctx, i, got[i], want[i])
		}
	}
}

func checkSyntheticCasesByAC(t *testing.T, ac string) {
	t.Helper()
	matched := 0
	for _, tc := range loadSyntheticParity(t) {
		if tc.AC != ac {
			continue
		}
		matched++
		t.Run(tc.Name, func(t *testing.T) {
			defer guard(t)
			g := New(tc.Projection)
			for start, wantAff := range tc.Affected {
				gotAff := g.Affected(start)
				if !slices.Equal(gotAff, wantAff) {
					t.Fatalf("Affected(%q) = %v, want %v", start, gotAff, wantAff)
				}
			}
			for wid, wantWork := range tc.Works {
				if got := g.Incoming(wid); !slices.Equal(got, wantWork.Incoming) {
					t.Fatalf("Incoming(%q) = %v, want %v", wid, got, wantWork.Incoming)
				}
				if got := g.Outgoing(wid); !slices.Equal(got, wantWork.Outgoing) {
					t.Fatalf("Outgoing(%q) = %v, want %v", wid, got, wantWork.Outgoing)
				}
				if got := g.Supports(wid); !slices.Equal(got, wantWork.Supports) {
					t.Fatalf("Supports(%q) = %v, want %v", wid, got, wantWork.Supports)
				}
				assertDecisionsEqual(t, wid, g.Decisions(wid), wantWork.Decisions)
				if got := g.WorkOutcomes(wid); !maps.Equal(got, wantWork.WorkOutcomes) {
					t.Fatalf("WorkOutcomes(%q) = %v, want %v", wid, got, wantWork.WorkOutcomes)
				}
				if got := g.Acquired(wid); !maps.Equal(got, wantWork.Acquired) {
					t.Fatalf("Acquired(%q) = %v, want %v", wid, got, wantWork.Acquired)
				}
				if got := g.ChangedOutcomes(wid); !slices.Equal(got, wantWork.ChangedOutcomes) {
					t.Fatalf("ChangedOutcomes(%q) = %v, want %v", wid, got, wantWork.ChangedOutcomes)
				}
				assertTransitionEqual(t, wid, g.Transition(wid), wantWork.Transition)
				assertIssuesEqual(t, wid+" reassign=false", g.Issues(wid, false), wantWork.IssuesFalse)
				assertIssuesEqual(t, wid+" reassign=true", g.Issues(wid, true), wantWork.IssuesTrue)
				assertEdgesEqual(t, wid, g.EdgesFor(wid), wantWork.EdgesFor)
			}
		})
	}
	if matched == 0 {
		t.Fatalf("no synthetic parity cases found for %s", ac)
	}
}

func loadGoldenProjections(t *testing.T) map[string]map[int64]projection.Projection {
	t.Helper()
	out := make(map[string]map[int64]projection.Projection)
	for _, name := range testvectors.GoldenNames() {
		sc := testvectors.Golden(name)
		byRev := make(map[int64]projection.Projection, len(sc.Snapshots))
		for _, snap := range sc.Snapshots {
			p, err := projection.FromMap(snap.Projection)
			if err != nil {
				t.Fatalf("projection.FromMap(%s rev %d): %v", name, snap.Revision, err)
			}
			byRev[snap.Revision] = p
		}
		out[name] = byRev
	}
	return out
}

func loadGoldenSuite(t *testing.T) (map[string]map[int64]projection.Projection, []paritySnapshot) {
	t.Helper()
	golden := loadGoldenProjections(t)
	snapshots := loadGoldenParity(t)

	type snapKey struct {
		scenario string
		revision int64
	}
	byKey := make(map[snapKey]paritySnapshot, len(snapshots))
	for _, snap := range snapshots {
		k := snapKey{snap.Scenario, snap.Revision}
		if _, dup := byKey[k]; dup {
			t.Fatalf("duplicate parity.json entry for %s rev %d", snap.Scenario, snap.Revision)
		}
		byKey[k] = snap
	}

	matched := 0
	for _, name := range testvectors.GoldenNames() {
		for rev, p := range golden[name] {
			var wantWorks, wantAssumps []string
			for _, r := range p.Records {
				switch r.Kind {
				case "WorkItem":
					wantWorks = append(wantWorks, r.ID)
				case "Assumption":
					wantAssumps = append(wantAssumps, r.ID)
				}
			}
			slices.Sort(wantWorks)
			slices.Sort(wantAssumps)

			entry, hasEntry := byKey[snapKey{name, rev}]
			if len(wantWorks) == 0 && len(wantAssumps) == 0 {
				if hasEntry {
					t.Fatalf("unexpected parity.json entry for %s rev %d with no WorkItem or Assumption", name, rev)
				}
				continue
			}
			if !hasEntry {
				t.Fatalf("missing parity.json entry for %s rev %d (works=%v assumptions=%v)", name, rev, wantWorks, wantAssumps)
			}
			matched++
			gotWorks := slices.Sorted(maps.Keys(entry.Works))
			if !slices.Equal(gotWorks, wantWorks) {
				t.Fatalf("%s rev %d parity.json works = %v, want %v", name, rev, gotWorks, wantWorks)
			}
			gotAssumps := slices.Sorted(maps.Keys(entry.Assumptions))
			if !slices.Equal(gotAssumps, wantAssumps) {
				t.Fatalf("%s rev %d parity.json assumptions = %v, want %v", name, rev, gotAssumps, wantAssumps)
			}
		}
	}
	if matched != len(snapshots) {
		t.Fatalf("parity.json contains %d entries, but only %d matched golden snapshots", len(snapshots), matched)
	}
	return golden, snapshots
}

// AC-1: The continuity overlay's invalidated assumption affects exactly the
// decision and work it names, and leaves the listed siblings untouched.
func TestAC1_ContinuityOverlayAffectedAndUnaffected(t *testing.T) {
	defer guard(t)

	checkSyntheticCasesByAC(t, "AC-1")

	lc := testvectors.Lifecycle()
	ov := lc.ContinuityOverlay
	invalidated, _ := ov["invalidated_assumption"].(string)
	decision, _ := ov["decision_under_reconsideration"].(string)
	branches, _ := ov["independent_branches"].([]any)
	siblings, _ := ov["unaffected_original_siblings"].([]any)

	var staleWork, submittedWork string
	for _, raw := range branches {
		b, _ := raw.(map[string]any)
		if b["state"] == "stale" {
			staleWork, _ = b["work"].(string)
		}
		if b["state"] == "submitted" {
			submittedWork, _ = b["work"].(string)
		}
	}

	var ovCase syntheticCase
	for _, tc := range loadSyntheticParity(t) {
		if tc.Name == "continuity_overlay" {
			ovCase = tc
			break
		}
	}
	if ovCase.Name == "" {
		t.Fatal("continuity_overlay case missing from synthetic_parity.json")
	}

	g := New(ovCase.Projection)
	affected := g.Affected(invalidated)
	wantAffected := []string{decision, staleWork}
	slices.Sort(wantAffected)
	if !slices.Equal(affected, wantAffected) {
		t.Fatalf("Affected(%q) = %v, want %v", invalidated, affected, wantAffected)
	}
	if slices.Contains(affected, submittedWork) {
		t.Fatalf("Affected(%q) unexpectedly contains %q", invalidated, submittedWork)
	}
	for _, raw := range siblings {
		sib, _ := raw.(string)
		if slices.Contains(affected, sib) {
			t.Fatalf("Affected(%q) unexpectedly contains sibling %q", invalidated, sib)
		}
		if iss := g.Issues(sib, false); len(iss) != 0 {
			t.Fatalf("Issues(%q, false) = %+v, want empty", sib, iss)
		}
	}
}

// AC-2: A decision is entered only when it is not superseded and the record it
// was reached from is among its triggers.
func TestAC2_DecisionBoundaryEntryAndDecisionsFilter(t *testing.T) {
	defer guard(t)
	checkSyntheticCasesByAC(t, "AC-2")
}

// AC-3: Diamonds and cycles terminate, and each ID appears once.
func TestAC3_DiamondsCyclesAndDeepChains(t *testing.T) {
	defer guard(t)
	checkSyntheticCasesByAC(t, "AC-3")
}

// AC-4: Supports and Decisions equal the reference for every WorkItem in every
// golden snapshot.
func TestAC4_GoldenSupportsAndDecisionsParity(t *testing.T) {
	defer guard(t)

	t.Run("golden", func(t *testing.T) {
		defer guard(t)
		golden, snapshots := loadGoldenSuite(t)

		for _, snap := range snapshots {
			p, ok := golden[snap.Scenario][snap.Revision]
			if !ok {
				t.Fatalf("missing golden projection %s rev %d", snap.Scenario, snap.Revision)
			}
			g := New(p)
			for assumpID, wantAff := range snap.Assumptions {
				gotAff := g.Affected(assumpID)
				if !slices.Equal(gotAff, wantAff) {
					t.Fatalf("%s rev %d Affected(%q) = %v, want %v", snap.Scenario, snap.Revision, assumpID, gotAff, wantAff)
				}
			}
			for workID, wantWork := range snap.Works {
				gotSup := g.Supports(workID)
				if !slices.Equal(gotSup, wantWork.Supports) {
					t.Fatalf("%s rev %d Supports(%q) = %v, want %v", snap.Scenario, snap.Revision, workID, gotSup, wantWork.Supports)
				}
				assertDecisionsEqual(t, snap.Scenario+"/"+workID, g.Decisions(workID), wantWork.Decisions)
			}
		}
	})

	t.Run("contract_example_and_edge_insertion_invariant", func(t *testing.T) {
		defer guard(t)
		// Contract example: W-a -> W-b, W-b -> D-1, D-1 -> A-1 => Supports("W-a") = ["D-1", "W-b"].
		records := []projection.Record{
			{ID: "A-1", Kind: "Assumption", Commitment: "C1", Changed: 1, Fields: map[string]any{"state": "held"}},
			{ID: "D-1", Kind: "Decision", Commitment: "C1", Changed: 1, Fields: map[string]any{
				"state": "effective", "triggers": []any{"A-1"}, "support": []any{"A-1"}, "choice": "c", "effective_revision": int64(1),
			}},
			{ID: "W-a", Kind: "WorkItem", Commitment: "C1", Changed: 1, Fields: map[string]any{"state": "open", "generation": int64(1), "parent": nil}},
			{ID: "W-b", Kind: "WorkItem", Commitment: "C1", Changed: 1, Fields: map[string]any{"state": "open", "generation": int64(1), "parent": nil}},
		}
		baseEdges := []projection.Edge{
			{Kind: "depends_on", FromID: "D-1", ToID: "A-1", Changed: 1},
			{Kind: "depends_on", FromID: "W-a", ToID: "W-b", Changed: 1},
		}
		gBefore := New(projection.Projection{Records: records, Receipts: []projection.Receipt{}, Edges: baseEdges})
		if got := gBefore.Supports("W-a"); !slices.Equal(got, []string{"W-b"}) {
			t.Fatalf("Supports(W-a) before insertion = %v, want [W-b]", got)
		}
		if got := gBefore.Affected("A-1"); !slices.Equal(got, []string{"D-1"}) {
			t.Fatalf("Affected(A-1) before insertion = %v, want [D-1]", got)
		}

		afterEdges := append(slices.Clone(baseEdges), projection.Edge{Kind: "depends_on", FromID: "W-b", ToID: "D-1", Changed: 2})
		gAfter := New(projection.Projection{Records: records, Receipts: []projection.Receipt{}, Edges: afterEdges})
		if got := gAfter.Supports("W-a"); !slices.Equal(got, []string{"D-1", "W-b"}) {
			t.Fatalf("Supports(W-a) after insertion = %v, want [D-1 W-b]", got)
		}
		if got := gAfter.Affected("A-1"); !slices.Equal(got, []string{"D-1", "W-a", "W-b"}) {
			t.Fatalf("Affected(A-1) after insertion = %v, want [D-1 W-a W-b]", got)
		}
	})
}

// AC-5: Issues, with reassign false and true, equals the reference for every
// WorkItem in every golden snapshot.
func TestAC5_GoldenIssuesParity(t *testing.T) {
	defer guard(t)

	t.Run("golden", func(t *testing.T) {
		defer guard(t)
		golden, snapshots := loadGoldenSuite(t)

		for _, snap := range snapshots {
			p, ok := golden[snap.Scenario][snap.Revision]
			if !ok {
				t.Fatalf("missing golden projection %s rev %d", snap.Scenario, snap.Revision)
			}
			g := New(p)
			for workID, wantWork := range snap.Works {
				assertIssuesEqual(t, snap.Scenario+"/"+workID+" reassign=false", g.Issues(workID, false), wantWork.IssuesFalse)
				assertIssuesEqual(t, snap.Scenario+"/"+workID+" reassign=true", g.Issues(workID, true), wantWork.IssuesTrue)
			}
		}
	})

	t.Run("synthetic", func(t *testing.T) {
		defer guard(t)
		checkSyntheticCasesByAC(t, "AC-5")
	})
}

// AC-6: Transition equals the reference for every WorkItem in every golden
// snapshot, including nil.
func TestAC6_GoldenTransitionParity(t *testing.T) {
	defer guard(t)

	t.Run("golden", func(t *testing.T) {
		defer guard(t)
		golden, snapshots := loadGoldenSuite(t)

		for _, snap := range snapshots {
			p, ok := golden[snap.Scenario][snap.Revision]
			if !ok {
				t.Fatalf("missing golden projection %s rev %d", snap.Scenario, snap.Revision)
			}
			g := New(p)
			for workID, wantWork := range snap.Works {
				assertTransitionEqual(t, snap.Scenario+"/"+workID, g.Transition(workID), wantWork.Transition)
			}
		}
	})

	t.Run("synthetic", func(t *testing.T) {
		defer guard(t)
		checkSyntheticCasesByAC(t, "AC-6")
	})
}

// TestGraphMethods_GoldenParity checks Incoming, Outgoing, WorkOutcomes,
// Acquired, ChangedOutcomes and EdgesFor against the reference for every
// WorkItem in every golden snapshot.
func TestGraphMethods_GoldenParity(t *testing.T) {
	defer guard(t)

	golden, snapshots := loadGoldenSuite(t)

	for _, snap := range snapshots {
		p, ok := golden[snap.Scenario][snap.Revision]
		if !ok {
			t.Fatalf("missing golden projection %s rev %d", snap.Scenario, snap.Revision)
		}
		g := New(p)
		for workID, wantWork := range snap.Works {
			if got := g.Incoming(workID); !slices.Equal(got, wantWork.Incoming) {
				t.Fatalf("%s rev %d Incoming(%q) = %v, want %v", snap.Scenario, snap.Revision, workID, got, wantWork.Incoming)
			}
			if got := g.Outgoing(workID); !slices.Equal(got, wantWork.Outgoing) {
				t.Fatalf("%s rev %d Outgoing(%q) = %v, want %v", snap.Scenario, snap.Revision, workID, got, wantWork.Outgoing)
			}
			if got := g.WorkOutcomes(workID); !maps.Equal(got, wantWork.WorkOutcomes) {
				t.Fatalf("%s rev %d WorkOutcomes(%q) = %v, want %v", snap.Scenario, snap.Revision, workID, got, wantWork.WorkOutcomes)
			}
			if got := g.Acquired(workID); !maps.Equal(got, wantWork.Acquired) {
				t.Fatalf("%s rev %d Acquired(%q) = %v, want %v", snap.Scenario, snap.Revision, workID, got, wantWork.Acquired)
			}
			if got := g.ChangedOutcomes(workID); !slices.Equal(got, wantWork.ChangedOutcomes) {
				t.Fatalf("%s rev %d ChangedOutcomes(%q) = %v, want %v", snap.Scenario, snap.Revision, workID, got, wantWork.ChangedOutcomes)
			}
			assertEdgesEqual(t, snap.Scenario+"/"+workID, g.EdgesFor(workID), wantWork.EdgesFor)
		}
	}
}
