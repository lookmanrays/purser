// Package scheduler selects waves from trusted scheduling snapshots.
package scheduler

import "github.com/lookmanrays/purser/internal/kernel/view"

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
	Code    string
}

var unimplemented = func() { panic("unimplemented: P4-04a") }

// SelectWave selects the next wave from a trusted scheduling snapshot.
func SelectWave(_ []view.FrontierItem, _ []WaveNode, _ WaveCapacity) (Wave, error) {
	unimplemented()
	return Wave{}, nil
}
