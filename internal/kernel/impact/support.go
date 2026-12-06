package impact

import (
	"maps"
	"slices"
)

// WorkOutcomes returns direct WorkItem support outcomes. An empty string means
// the support has no current qualifying closure.
func (g *Graph) WorkOutcomes(work string) map[string]string {
	result := make(map[string]string)
	for _, key := range g.outgoing[work] {
		row := g.records[key]
		if row.Kind != workItem {
			continue
		}
		var outcome string
		if row.Fields["state"] == "closed" {
			outcome, _ = row.Fields["closed_outcome"].(string)
		}
		result[key] = outcome
	}
	return result
}

// Acquired returns the direct outcomes bound by the assignment or structural generation.
func (g *Graph) Acquired(work string) map[string]string {
	fields := g.records[work].Fields
	source := fields["structural_supports"]
	if assignment, _ := fields["assignment"].(string); assignment != "" {
		source = g.records[assignment].Fields["work_supports"]
	}
	result := make(map[string]string)
	switch values := source.(type) {
	case map[string]any:
		for key, value := range values {
			result[key], _ = value.(string)
		}
	case map[string]string:
		maps.Copy(result, values)
	}
	return result
}

// ChangedOutcomes returns sorted IDs of acquired supports that were removed or
// have a different qualifying outcome.
func (g *Graph) ChangedOutcomes(work string) []string {
	return changedOutcomes(g.Acquired(work), g.WorkOutcomes(work))
}

func changedOutcomes(acquired, live map[string]string) []string {
	var changed []string
	for key, previous := range acquired {
		if outcome, present := live[key]; !present || (outcome != "" && outcome != previous) {
			changed = append(changed, key)
		}
	}
	slices.Sort(changed)
	return changed
}

// Transition is the data of a WorkSupportUpdated event.
type Transition struct {
	ID         string
	Commitment string
	State      string
	Generation int64
	Supports   map[string]string
	Causes     []string // sorted
}

// Transition computes the next support update, or returns nil if no update is needed.
func (g *Graph) Transition(work string) *Transition {
	row := g.records[work]
	fields := row.Fields
	state, _ := fields["state"].(string)
	prior := g.Acquired(work)
	if len(g.outgoing[work]) == 0 && len(prior) == 0 && state != "stale" {
		return nil
	}
	causes := make(map[string]struct{})
	for _, cause := range stringList(fields["causes"]) {
		causes[cause] = struct{}{}
	}
	live := g.WorkOutcomes(work)
	changed := changedOutcomes(prior, live)
	generation, _ := fields["generation"].(int64)
	supports := prior
	if assignment, _ := fields["assignment"].(string); assignment != "" {
		if len(changed) == 0 || state == "stale" {
			return nil
		}
		state = "stale"
		for _, key := range changed {
			causes[key] = struct{}{}
		}
	} else {
		_, isParent := g.parents[work]
		coverage, _ := fields["coverage"].(map[string]any)
		if !isParent && len(coverage) == 0 {
			return nil
		}
		supports = make(map[string]string, len(live))
		for key, outcome := range live {
			if outcome != "" {
				supports[key] = outcome
			} else if previous, acquired := prior[key]; acquired {
				supports[key] = previous
			}
		}
		recovered := state == "stale" && len(g.Issues(work, true)) == 0
		if maps.Equal(prior, supports) && !recovered {
			return nil
		}
		if len(changed) != 0 || recovered {
			generation++
			if recovered || state == "closed" {
				state = "open"
			}
		}
		if recovered {
			clear(causes)
		}
	}
	return &Transition{
		ID: work, Commitment: row.Commitment, State: state, Generation: generation,
		Supports: supports, Causes: slices.Sorted(maps.Keys(causes)),
	}
}

// Issue describes an invalidated support or unmet dependency.
type Issue struct {
	Code string   // invalidated_support or unmet_dependency, in that order
	Refs []string // sorted
}

// Issues returns invalidated supports before unmet dependencies. Reassignment
// skips the work item's own invalidation checks.
func (g *Graph) Issues(work string, reassign bool) []Issue {
	nodes := g.supportSet(work)
	_, selfSupport := nodes[work]
	nodes[work] = struct{}{}
	invalid := make(map[string]struct{})
	waiting := make(map[string]struct{})
	for key := range nodes {
		row := g.records[key]
		state, _ := row.Fields["state"].(string)
		if row.Kind == workItem {
			if (key != work || selfSupport) && state != "closed" {
				waiting[key] = struct{}{}
			}
			if key == work && reassign {
				continue
			}
			for _, changed := range g.ChangedOutcomes(key) {
				invalid[key] = struct{}{}
				invalid[changed] = struct{}{}
			}
			if state != "stale" {
				continue
			}
		} else if state != "reconsidering" && state != "invalidated" {
			continue
		}
		invalid[key] = struct{}{}
		for _, cause := range stringList(row.Fields["causes"]) {
			invalid[cause] = struct{}{}
		}
	}
	// Preserve the assumption ID when an invalidating cause is an observation.
	for _, key := range slices.Collect(maps.Keys(invalid)) {
		row := g.records[key]
		if assumption, ok := row.Fields["assumption"].(string); row.Kind == "Observation" && ok {
			invalid[assumption] = struct{}{}
		}
	}
	var result []Issue
	if len(invalid) != 0 {
		result = append(result, Issue{Code: "invalidated_support", Refs: slices.Sorted(maps.Keys(invalid))})
	}
	if len(waiting) != 0 {
		result = append(result, Issue{Code: "unmet_dependency", Refs: slices.Sorted(maps.Keys(waiting))})
	}
	return result
}
