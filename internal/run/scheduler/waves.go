// Package scheduler selects waves from trusted scheduling snapshots.
package scheduler

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/view"
)

// WaveNode describes work and its requirements at the scheduling revision.
type WaveNode struct {
	ID            string
	Dependencies  []string
	Closed        bool
	Frozen        bool
	Write         []string
	GPUSlots      int
	Provider      string
	CostUSDMicros int64
}

// WaveCapacity holds the resources still available for the wave.
type WaveCapacity struct {
	Workers         int
	GPUSlots        int
	Starts          map[string]int
	BudgetUSDMicros int64
	RunningWrites   []string
}

// Wave reports the selected work IDs and selection code.
type Wave struct {
	WorkIDs []string
	Code    string // planned, idle, or budget_exhausted
}

type waveWork struct {
	WaveNode
	prefixes          [][]string
	openDependency    bool
	unvisitedChildren int
	pathLength        int
}

// SelectWave selects the next wave from a trusted scheduling snapshot.
func SelectWave(frontier []view.FrontierItem, nodes []WaveNode, remaining WaveCapacity) (Wave, error) {
	eligible, occupied, valid := prepareWave(frontier, nodes, remaining)
	if !valid {
		return Wave{}, &codec.Error{Code: "invalid_input"}
	}

	wave := Wave{WorkIDs: []string{}, Code: "idle"}
	if len(eligible) == 0 {
		return wave, nil
	}
	if remaining.BudgetUSDMicros <= 0 || !slices.ContainsFunc(eligible, func(work *waveWork) bool {
		return work.CostUSDMicros <= remaining.BudgetUSDMicros
	}) {
		wave.Code = "budget_exhausted"
		return wave, nil
	}

	slices.SortFunc(eligible, func(a, b *waveWork) int {
		return cmp.Or(cmp.Compare(b.pathLength, a.pathLength), cmp.Compare(a.ID, b.ID))
	})
	starts := maps.Clone(remaining.Starts)
	for _, work := range eligible {
		if remaining.Workers == 0 || remaining.BudgetUSDMicros == 0 {
			break
		}
		if work.GPUSlots > remaining.GPUSlots || work.CostUSDMicros > remaining.BudgetUSDMicros ||
			(work.Provider != "" && starts[work.Provider] == 0) || scopesOverlap(work.prefixes, occupied) {
			continue
		}
		wave.WorkIDs = append(wave.WorkIDs, work.ID)
		remaining.Workers--
		remaining.GPUSlots -= work.GPUSlots
		remaining.BudgetUSDMicros -= work.CostUSDMicros
		if work.Provider != "" {
			starts[work.Provider]--
		}
		occupied = append(occupied, work.prefixes...)
	}
	if len(wave.WorkIDs) > 0 {
		wave.Code = "planned"
	}
	return wave, nil
}

func prepareWave(frontier []view.FrontierItem, nodes []WaveNode, remaining WaveCapacity) ([]*waveWork, [][]string, bool) {
	if remaining.Workers < 0 || remaining.GPUSlots < 0 {
		return nil, nil, false
	}
	for _, count := range remaining.Starts {
		if count < 0 {
			return nil, nil, false
		}
	}
	occupied, valid := scopePrefixes(remaining.RunningWrites)
	if !valid {
		return nil, nil, false
	}

	workByID := make(map[string]*waveWork, len(nodes))
	work := make([]waveWork, len(nodes))
	for i, node := range nodes {
		if !codec.ValidID(node.ID) || workByID[node.ID] != nil || node.GPUSlots < 0 || node.CostUSDMicros < 0 {
			return nil, nil, false
		}
		if _, ok := remaining.Starts[node.Provider]; node.Provider != "" && !ok {
			return nil, nil, false
		}
		prefixes, ok := scopePrefixes(node.Write)
		if !ok {
			return nil, nil, false
		}
		work[i] = waveWork{WaveNode: node, prefixes: prefixes}
		workByID[node.ID] = &work[i]
	}
	if !rankWaveGraph(work, workByID) {
		return nil, nil, false
	}

	var eligible []*waveWork
	seen := make(map[string]bool)
	for _, item := range frontier {
		if item.Action != "assign" {
			continue
		}
		node := workByID[item.Subject]
		if node == nil {
			return nil, nil, false
		}
		if !node.Closed && node.Frozen && !node.openDependency && !seen[node.ID] {
			eligible = append(eligible, node)
			seen[node.ID] = true
		}
	}
	return eligible, occupied, true
}

func rankWaveGraph(work []waveWork, workByID map[string]*waveWork) bool {
	seen := make(map[string]bool)
	for i := range work {
		node := &work[i]
		clear(seen)
		for _, id := range node.Dependencies {
			dependency := workByID[id]
			// A resolved dependency has already passed codec.ValidID.
			if dependency == nil || seen[id] {
				return false
			}
			seen[id] = true
			dependency.unvisitedChildren++
			node.openDependency = node.openDependency || !dependency.Closed
		}
	}

	// Visit sinks first. An edge contributes to path length only when both
	// endpoints are open, but even closed nodes participate in cycle checks.
	var ready []*waveWork
	for i := range work {
		node := &work[i]
		if !node.Closed {
			node.pathLength = 1
		}
		if node.unvisitedChildren == 0 {
			ready = append(ready, node)
		}
	}
	for i := 0; i < len(ready); i++ {
		node := ready[i]
		for _, id := range node.Dependencies {
			dependency := workByID[id]
			if !node.Closed && !dependency.Closed {
				dependency.pathLength = max(dependency.pathLength, node.pathLength+1)
			}
			dependency.unvisitedChildren--
			if dependency.unvisitedChildren == 0 {
				ready = append(ready, dependency)
			}
		}
	}
	return len(ready) == len(work)
}

func scopePrefixes(globs []string) ([][]string, bool) {
	prefixes := make([][]string, 0, len(globs))
	for _, glob := range globs {
		components := strings.Split(glob, "/")
		length := 0
		for i, component := range components {
			if component == "" || component == "." || component == ".." {
				return nil, false
			}
			literal := true
			for j := 0; j < len(component); j++ {
				b := component[j]
				if b < ' ' || b == 0x7f || b == '\\' {
					return nil, false
				}
				if b > unicode.MaxASCII || strings.ContainsRune("*?[]{}()", rune(b)) {
					literal = false
				}
			}
			if literal && i == length {
				components[i] = strings.ToLower(component)
				length++
			}
		}
		prefixes = append(prefixes, components[:length])
	}
	return prefixes, true
}

func scopesOverlap(left, right [][]string) bool {
	for _, a := range left {
		for _, b := range right {
			if prefixesOverlap(a, b) {
				return true
			}
		}
	}
	return false
}

func prefixesOverlap(a, b []string) bool {
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
