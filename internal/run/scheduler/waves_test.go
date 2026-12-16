package scheduler

import (
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/view"
)

func guardWave(t *testing.T) {
	if r := recover(); r != nil {
		t.Fatalf("panic: %v", r)
	}
}

func assignSubjects(ids ...string) []view.FrontierItem {
	frontier := make([]view.FrontierItem, 0, len(ids))
	for _, id := range ids {
		frontier = append(frontier, view.FrontierItem{Action: "assign", Subject: id})
	}
	return frontier
}

func assertWave(t *testing.T, frontier []view.FrontierItem, nodes []WaveNode, capacity WaveCapacity, want Wave) {
	t.Helper()
	got, err := SelectWave(frontier, nodes, capacity)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("SelectWave = %#v, %v; want %#v, nil", got, err, want)
	}
}

func assertInvalidWave(t *testing.T, frontier []view.FrontierItem, nodes []WaveNode, capacity WaveCapacity) {
	t.Helper()
	got, err := SelectWave(frontier, nodes, capacity)
	want := codec.Error{Code: "invalid_input"}
	failure, ok := err.(*codec.Error)
	if !ok || failure == nil || *failure != want {
		t.Errorf("SelectWave error = %T (%#v); want *codec.Error (%#v)", err, err, want)
	}
	if got.WorkIDs != nil || got.Code != "" {
		t.Errorf("SelectWave = %#v on invalid input; want the zero Wave", got)
	}
}

func TestAC1_EligibilityFromFrontierAndClosure(t *testing.T) {
	defer guardWave(t)
	const closedID, readyID = "W-done_1.0", "W-next_2.1"
	nodes := []WaveNode{
		{ID: "A", Closed: true, Frozen: true},
		{ID: "B", Frozen: true, Dependencies: []string{"A"}},
		{ID: "C", Frozen: true, Dependencies: []string{"B"}},
		{ID: "D", Frozen: true, Dependencies: []string{"A", "C"}},
		{ID: "E", Dependencies: []string{"A"}},
		{ID: "F", Frozen: true},
		{ID: "G", Frozen: true},
		{ID: closedID, Closed: true, Frozen: true},
		{ID: readyID, Frozen: true, Dependencies: []string{closedID}},
	}
	frontier := append(assignSubjects("A", "B", "C", "D", "E", "B", readyID),
		view.FrontierItem{Action: "execute", Subject: "F"},
		view.FrontierItem{Action: "principal_approve", Subject: "Approval"})
	capacity := WaveCapacity{Workers: 7, BudgetUSDMicros: 10}

	// Selecting B does not close it. C and D remain blocked for this snapshot.
	assertWave(t, frontier, nodes, capacity, Wave{WorkIDs: []string{"B", readyID}, Code: "planned"})
}

func TestAC1_MalformedGraph(t *testing.T) {
	defer guardWave(t)
	cases := []struct {
		name  string
		nodes []WaveNode
	}{
		{"unknown dependency", []WaveNode{{ID: "B", Dependencies: []string{"Missing"}}}},
		{"duplicate ID", []WaveNode{{ID: "B"}, {ID: "B", Closed: true}}},
		{"duplicate dependency", []WaveNode{{ID: "B", Closed: true}, {ID: "C", Dependencies: []string{"B", "B"}}}},
		{"self cycle", []WaveNode{{ID: "B", Dependencies: []string{"B"}}}},
		{"cycle through closed work", []WaveNode{
			{ID: "B", Closed: true, Dependencies: []string{"C"}},
			{ID: "C", Dependencies: []string{"D"}},
			{ID: "D", Dependencies: []string{"B"}},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer guardWave(t)
			nodes := append([]WaveNode{{ID: "A", Frozen: true}}, tc.nodes...)
			assertInvalidWave(t, assignSubjects("A"), nodes, WaveCapacity{Workers: 1, BudgetUSDMicros: 10})
		})
	}
}

func TestAC2_CriticalPathOrderAndInputPermutations(t *testing.T) {
	defer guardWave(t)
	// Long has a path of four open nodes, Wide has a diamond with a path of
	// three, and Barrier's descendants are reached only through closed work.
	nodes := []WaveNode{
		{ID: "a", Frozen: true},
		{ID: "End", Dependencies: []string{"Right", "Left"}},
		{ID: "Wide", Frozen: true, Write: []string{"wide/b/**", "wide/a/**"}},
		{ID: "Z", Frozen: true},
		{ID: "Left", Dependencies: []string{"Wide"}},
		{ID: "Long", Frozen: true, Provider: "local", CostUSDMicros: 1},
		{ID: "Tail", Dependencies: []string{"Link"}},
		{ID: "Extra", Dependencies: []string{"Wide"}},
		{ID: "First", Dependencies: []string{"Long"}},
		{ID: "Barrier", Frozen: true},
		{ID: "Right", Dependencies: []string{"Wide"}},
		{ID: "Link", Dependencies: []string{"First"}},
		{ID: "Closed", Closed: true, Dependencies: []string{"Barrier"}},
		{ID: "After", Dependencies: []string{"Closed"}},
		{ID: "Later", Dependencies: []string{"After"}},
		{ID: "Last", Dependencies: []string{"Later"}},
	}
	frontier := assignSubjects("a", "Z", "Wide", "Barrier", "Long")
	capacity := WaveCapacity{
		Workers: 5, BudgetUSDMicros: 10, Starts: map[string]int{"local": 1},
		RunningWrites: []string{"running/b/**", "running/a/**"},
	}
	want := Wave{WorkIDs: []string{"Long", "Wide", "Barrier", "Z", "a"}, Code: "planned"}

	for _, order := range []string{"original", "reversed"} {
		t.Run(order, func(t *testing.T) {
			defer guardWave(t)
			rows := slices.Clone(frontier)
			facts := cloneWaveNodes(nodes)
			pool := capacity
			pool.RunningWrites = slices.Clone(capacity.RunningWrites)
			pool.Starts = maps.Clone(capacity.Starts)
			if order == "reversed" {
				slices.Reverse(rows)
				slices.Reverse(facts)
				for i := range facts {
					slices.Reverse(facts[i].Dependencies)
					slices.Reverse(facts[i].Write)
				}
				slices.Reverse(pool.RunningWrites)
			}
			beforeRows, beforeFacts := slices.Clone(rows), cloneWaveNodes(facts)
			beforePool := pool
			beforePool.RunningWrites = slices.Clone(pool.RunningWrites)
			beforePool.Starts = maps.Clone(pool.Starts)
			assertWave(t, rows, facts, pool, want)
			if !reflect.DeepEqual(rows, beforeRows) || !reflect.DeepEqual(facts, beforeFacts) ||
				!reflect.DeepEqual(pool, beforePool) {
				t.Fatal("SelectWave mutated caller-owned inputs")
			}
		})
	}
}

func cloneWaveNodes(nodes []WaveNode) []WaveNode {
	cloned := slices.Clone(nodes)
	for i := range cloned {
		cloned[i].Dependencies = slices.Clone(nodes[i].Dependencies)
		cloned[i].Write = slices.Clone(nodes[i].Write)
	}
	return cloned
}

func TestAC3_ContractExamplePrefersChainOverConflictingPeer(t *testing.T) {
	defer guardWave(t)
	// The first SelectWave example in contracts/run/waves.yaml.
	nodes := []WaveNode{
		{ID: "A", Frozen: true, Write: []string{"src/**"}, CostUSDMicros: 1},
		{ID: "B", Dependencies: []string{"A"}, Frozen: true, Write: []string{"other/b.go"}, CostUSDMicros: 1},
		{ID: "D", Frozen: true, Write: []string{"src/x.go"}, CostUSDMicros: 1},
	}
	assertWave(t, assignSubjects("D", "A"), nodes, WaveCapacity{Workers: 2, BudgetUSDMicros: 10},
		Wave{WorkIDs: []string{"A"}, Code: "planned"})
}

func TestAC3_RunningAndSelectedWriteScopes(t *testing.T) {
	defer guardWave(t)
	cases := []struct {
		name     string
		first    []string
		second   []string
		disjoint bool
	}{
		{"same file", []string{"src/a.go"}, []string{"src/a.go"}, false},
		{"file and descendant", []string{"src/a.go"}, []string{"src/a.go/child"}, false},
		{"ASCII case alias", []string{"Src/FILE.go"}, []string{"src/file.go"}, false},
		{"star before differing component", []string{"src/*/left"}, []string{"src/right"}, false},
		{"question mark", []string{"src/q?/left"}, []string{"src/right"}, false},
		{"opening bracket", []string{"src/a[/left"}, []string{"src/right"}, false},
		{"closing bracket", []string{"src/a]/left"}, []string{"src/right"}, false},
		{"opening brace", []string{"src/a{/left"}, []string{"src/right"}, false},
		{"closing brace", []string{"src/a}/left"}, []string{"src/right"}, false},
		{"opening parenthesis", []string{"src/a(/left"}, []string{"src/right"}, false},
		{"closing parenthesis", []string{"src/a)/left"}, []string{"src/right"}, false},
		{"non-ASCII component", []string{"src/café/left"}, []string{"src/right"}, false},
		{"no literal prefix", []string{"**/left"}, []string{"other/right"}, false},
		{"one overlapping pair", []string{"docs/**", "src/**"}, []string{"other/**", "src/a.go"}, false},
		{"different literal components before wildcard", []string{"Src/left/**"}, []string{"src/right/**"}, true},
		{"shared bytes within distinct components", []string{"src/a"}, []string{"src/ab/a"}, true},
		{"empty write list", []string{"**"}, nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name+"/running", func(t *testing.T) {
			defer guardWave(t)
			nodes := []WaveNode{{ID: "B", Frozen: true, Write: tc.second}}
			capacity := WaveCapacity{Workers: 1, BudgetUSDMicros: 10, RunningWrites: tc.first}
			want := Wave{WorkIDs: []string{}, Code: "idle"}
			if tc.disjoint {
				want = Wave{WorkIDs: []string{"B"}, Code: "planned"}
			}
			assertWave(t, assignSubjects("B"), nodes, capacity, want)
		})
		t.Run(tc.name+"/selected", func(t *testing.T) {
			defer guardWave(t)
			nodes := []WaveNode{
				{ID: "A", Frozen: true, Write: tc.first},
				{ID: "B", Frozen: true, Write: tc.second},
				{ID: "C", Frozen: true},
			}
			capacity := WaveCapacity{Workers: 3, BudgetUSDMicros: 10}
			want := Wave{WorkIDs: []string{"A", "C"}, Code: "planned"}
			if tc.disjoint {
				want.WorkIDs = []string{"A", "B", "C"}
			}
			assertWave(t, assignSubjects("C", "B", "A"), nodes, capacity, want)
		})
	}
}

func TestAC4_CapacityAtAndPastTheLimit(t *testing.T) {
	defer guardWave(t)
	cases := []struct {
		name     string
		capacity WaveCapacity
		first    WaveNode
		second   WaveNode
		want     []string
	}{
		{"workers", WaveCapacity{Workers: 1, BudgetUSDMicros: 10}, WaveNode{}, WaveNode{}, []string{"A"}},
		{"GPU", WaveCapacity{Workers: 3, GPUSlots: 2, BudgetUSDMicros: 10},
			WaveNode{GPUSlots: 2}, WaveNode{GPUSlots: 1}, []string{"A", "C"}},
		{"provider", WaveCapacity{Workers: 3, Starts: map[string]int{"local": 1}, BudgetUSDMicros: 10},
			WaveNode{Provider: "local"}, WaveNode{Provider: "local"}, []string{"A", "C"}},
		{"budget", WaveCapacity{Workers: 3, BudgetUSDMicros: 3},
			WaveNode{CostUSDMicros: 3}, WaveNode{CostUSDMicros: 1}, []string{"A"}},
		{"remaining budget too small for next node", WaveCapacity{Workers: 3, BudgetUSDMicros: 3},
			WaveNode{CostUSDMicros: 2}, WaveNode{CostUSDMicros: 2}, []string{"A", "C"}},
		{"skip unaffordable first node", WaveCapacity{Workers: 3, BudgetUSDMicros: 3},
			WaveNode{CostUSDMicros: 4}, WaveNode{CostUSDMicros: 3}, []string{"B"}},
		{"all limits exact", WaveCapacity{Workers: 1, GPUSlots: 2, Starts: map[string]int{"local": 1}, BudgetUSDMicros: 3},
			WaveNode{GPUSlots: 2, Provider: "local", CostUSDMicros: 3}, WaveNode{}, []string{"A"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer guardWave(t)
			first, second := tc.first, tc.second
			first.ID, first.Frozen = "A", true
			second.ID, second.Frozen = "B", true
			nodes := []WaveNode{first, second, {ID: "C", Frozen: true}}
			assertWave(t, assignSubjects("C", "B", "A"), nodes, tc.capacity,
				Wave{WorkIDs: tc.want, Code: "planned"})
		})
	}
}

func TestAC4_NamedProvidersHaveSeparateStartLimits(t *testing.T) {
	defer guardWave(t)
	nodes := []WaveNode{
		{ID: "A", Frozen: true, Provider: "local"},
		{ID: "B", Frozen: true, Provider: "local"},
		{ID: "C", Frozen: true, Provider: "remote"},
		{ID: "D", Frozen: true, Provider: "remote"},
	}
	capacity := WaveCapacity{
		Workers: 4, BudgetUSDMicros: 10, Starts: map[string]int{"local": 1, "remote": 1},
	}
	assertWave(t, assignSubjects("D", "C", "B", "A"), nodes, capacity,
		Wave{WorkIDs: []string{"A", "C"}, Code: "planned"})
}

func TestAC4_StartingBudgetExhausted(t *testing.T) {
	defer guardWave(t)
	// The second and third contract examples are the first two rows.
	cases := []struct {
		name   string
		budget int64
		cost   int64
	}{
		{"cost above positive budget", 2, 3},
		{"negative budget for free work", -1, 0},
		{"zero budget for free work", 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer guardWave(t)
			nodes := []WaveNode{{ID: "A", Frozen: true, CostUSDMicros: tc.cost}}
			assertWave(t, assignSubjects("A"), nodes, WaveCapacity{Workers: 1, BudgetUSDMicros: tc.budget},
				Wave{WorkIDs: []string{}, Code: "budget_exhausted"})
		})
	}
	t.Run("cheapest eligible exceeds budget", func(t *testing.T) {
		defer guardWave(t)
		nodes := []WaveNode{
			{ID: "A", Frozen: true, CostUSDMicros: 5},
			{ID: "B", Frozen: true, CostUSDMicros: 3},
			{ID: "C", Frozen: true},
		}
		assertWave(t, assignSubjects("A", "B"), nodes, WaveCapacity{BudgetUSDMicros: 2},
			Wave{WorkIDs: []string{}, Code: "budget_exhausted"})
	})
}

func TestAC5_IdleWithoutEligibleOrAdmissibleWork(t *testing.T) {
	defer guardWave(t)
	want := Wave{WorkIDs: []string{}, Code: "idle"}
	t.Run("no eligible work at negative budget", func(t *testing.T) {
		defer guardWave(t)
		nodes := []WaveNode{{ID: "A"}, {ID: "B", Frozen: true, Dependencies: []string{"A"}}}
		assertWave(t, assignSubjects("A", "B"), nodes, WaveCapacity{Workers: 2, BudgetUSDMicros: -1}, want)
	})

	cases := []struct {
		name     string
		capacity WaveCapacity
	}{
		{"no workers", WaveCapacity{GPUSlots: 1, Starts: map[string]int{"local": 1}, BudgetUSDMicros: 1}},
		{"no GPU", WaveCapacity{Workers: 1, Starts: map[string]int{"local": 1}, BudgetUSDMicros: 1}},
		{"no provider starts", WaveCapacity{Workers: 1, GPUSlots: 1, Starts: map[string]int{"local": 0}, BudgetUSDMicros: 1}},
		{"running scope conflict", WaveCapacity{Workers: 1, GPUSlots: 1, Starts: map[string]int{"local": 1},
			BudgetUSDMicros: 1, RunningWrites: []string{"src/**"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer guardWave(t)
			nodes := []WaveNode{{ID: "A", Frozen: true, GPUSlots: 1, Provider: "local", CostUSDMicros: 1, Write: []string{"src/a.go"}}}
			assertWave(t, assignSubjects("A"), nodes, tc.capacity, want)
		})
	}
}

func TestAC5_ValidatesWholeSnapshotBeforeSelection(t *testing.T) {
	defer guardWave(t)
	cases := []struct {
		name   string
		change func(*view.FrontierItem, *WaveNode, *WaveCapacity)
	}{
		{"unknown assign subject", func(row *view.FrontierItem, _ *WaveNode, _ *WaveCapacity) {
			row.Subject = "Missing"
		}},
		{"invalid node ID", func(_ *view.FrontierItem, node *WaveNode, _ *WaveCapacity) {
			node.ID = "bad id"
		}},
		{"invalid dependency ID", func(_ *view.FrontierItem, node *WaveNode, _ *WaveCapacity) {
			node.Dependencies = []string{"bad id"}
		}},
		{"negative workers", func(_ *view.FrontierItem, _ *WaveNode, capacity *WaveCapacity) {
			capacity.Workers = -1
		}},
		{"negative available GPU", func(_ *view.FrontierItem, _ *WaveNode, capacity *WaveCapacity) {
			capacity.GPUSlots = -1
		}},
		{"negative node GPU", func(_ *view.FrontierItem, node *WaveNode, _ *WaveCapacity) {
			node.GPUSlots = -1
		}},
		{"unused provider with negative start count", func(_ *view.FrontierItem, _ *WaveNode, capacity *WaveCapacity) {
			capacity.Starts = map[string]int{"local": -1}
		}},
		{"negative node cost", func(_ *view.FrontierItem, node *WaveNode, _ *WaveCapacity) {
			node.CostUSDMicros = -1
		}},
		{"unknown node provider", func(_ *view.FrontierItem, node *WaveNode, _ *WaveCapacity) {
			node.Provider = "local"
		}},
		{"malformed scope with exhausted budget", func(_ *view.FrontierItem, node *WaveNode, capacity *WaveCapacity) {
			node.Write = []string{"src/../other"}
			capacity.BudgetUSDMicros = 0
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer guardWave(t)
			frontier := assignSubjects("A", "A")
			nodes := []WaveNode{{ID: "A", Frozen: true}, {ID: "B", Closed: true}}
			capacity := WaveCapacity{Workers: 1, BudgetUSDMicros: 10}
			tc.change(&frontier[1], &nodes[1], &capacity)
			assertInvalidWave(t, frontier, nodes, capacity)
		})
	}
}

func TestAC5_RejectsMalformedNodeAndRunningGlobs(t *testing.T) {
	defer guardWave(t)
	cases := []struct {
		name string
		glob string
	}{
		{"empty", ""},
		{"absolute", "/src/a"},
		{"empty component", "src//a"},
		{"trailing slash", "src/"},
		{"dot component", "src/./a"},
		{"parent component", "src/../a"},
		{"backslash", "src\\a"},
		{"NUL", "src/a\x00b"},
		{"newline", "src/a\nb"},
		{"DEL", "src/a\x7fb"},
	}
	for _, tc := range cases {
		t.Run(tc.name+"/node", func(t *testing.T) {
			defer guardWave(t)
			nodes := []WaveNode{{ID: "A", Frozen: true}, {ID: "B", Closed: true, Write: []string{tc.glob}}}
			assertInvalidWave(t, assignSubjects("A"), nodes, WaveCapacity{Workers: 1, BudgetUSDMicros: 10})
		})
		t.Run(tc.name+"/running", func(t *testing.T) {
			defer guardWave(t)
			capacity := WaveCapacity{Workers: 1, BudgetUSDMicros: 10, RunningWrites: []string{tc.glob}}
			assertInvalidWave(t, assignSubjects("A"), []WaveNode{{ID: "A", Frozen: true}}, capacity)
		})
	}
}
