package impact

import (
	"maps"
	"slices"

	"github.com/lookmanrays/purser/internal/kernel/projection"
)

const (
	dependsOn = "depends_on"
	workItem  = "WorkItem"
	decision  = "Decision"
)

// Graph indexes the depends_on edges of one projection. Every method is pure.
type Graph struct {
	records  map[string]projection.Record
	parents  map[string]struct{}
	incoming map[string][]string
	outgoing map[string][]string
}

// New constructs a graph over one immutable projection.
func New(p projection.Projection) *Graph {
	g := &Graph{
		records:  make(map[string]projection.Record, len(p.Records)),
		parents:  make(map[string]struct{}),
		incoming: make(map[string][]string),
		outgoing: make(map[string][]string),
	}
	for _, row := range p.Records {
		g.records[row.ID] = row
		if parent, _ := row.Fields["parent"].(string); row.Kind == workItem && parent != "" {
			g.parents[parent] = struct{}{}
		}
	}
	for _, edge := range p.Edges {
		if edge.Kind == dependsOn {
			g.incoming[edge.ToID] = append(g.incoming[edge.ToID], edge.FromID)
			g.outgoing[edge.FromID] = append(g.outgoing[edge.FromID], edge.ToID)
		}
	}
	for _, index := range []map[string][]string{g.incoming, g.outgoing} {
		for id, adjacent := range index {
			slices.Sort(adjacent)
			index[id] = slices.Compact(adjacent)
		}
	}
	return g
}

// Incoming returns the sorted direct depends_on dependents of id.
func (g *Graph) Incoming(id string) []string { return slices.Clone(g.incoming[id]) }

// Outgoing returns the sorted direct depends_on supports of id.
func (g *Graph) Outgoing(id string) []string { return slices.Clone(g.outgoing[id]) }

// Affected returns sorted reverse-reachable IDs from start, excluding start.
func (g *Graph) Affected(start string) []string {
	found := map[string]struct{}{start: {}}
	pending := []string{start}
	for len(pending) != 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for _, other := range g.incoming[current] {
			if _, seen := found[other]; seen {
				continue
			}
			row := g.records[other]
			if row.Kind == decision && (row.Fields["state"] == "superseded" ||
				!slices.Contains(stringList(row.Fields["triggers"]), current)) {
				continue
			}
			found[other] = struct{}{}
			pending = append(pending, other)
		}
	}
	delete(found, start)
	return slices.Sorted(maps.Keys(found))
}

// Supports returns sorted transitive supports, continuing only through WorkItems.
func (g *Graph) Supports(work string) []string {
	return slices.Sorted(maps.Keys(g.supportSet(work)))
}

func (g *Graph) supportSet(work string) map[string]struct{} {
	found := make(map[string]struct{})
	pending := slices.Clone(g.outgoing[work])
	for len(pending) != 0 {
		key := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if _, seen := found[key]; seen {
			continue
		}
		found[key] = struct{}{}
		if g.records[key].Kind == workItem {
			pending = append(pending, g.outgoing[key]...)
		}
	}
	return found
}

// Decision summarizes an effective decision supporting a work item.
type Decision struct {
	ID       string
	Revision int64 // effective_revision
	Choice   string
	Support  []string
}

// Decisions returns effective decisions in the support closure, sorted by ID.
func (g *Graph) Decisions(work string) []Decision {
	var result []Decision
	for _, key := range g.Supports(work) {
		row := g.records[key]
		if row.Kind == decision && row.Fields["state"] == "effective" {
			revision, _ := row.Fields["effective_revision"].(int64)
			choice, _ := row.Fields["choice"].(string)
			result = append(result, Decision{
				ID: key, Revision: revision, Choice: choice,
				Support: stringList(row.Fields["support"]),
			})
		}
	}
	return result
}

// EdgesFor returns outgoing dependency identities for the work and its supports,
// sorted by source and target. The reference view omits edge revision metadata.
func (g *Graph) EdgesFor(work string) []projection.Edge {
	nodes := g.supportSet(work)
	nodes[work] = struct{}{}
	var result []projection.Edge
	for _, from := range slices.Sorted(maps.Keys(nodes)) {
		for _, to := range g.outgoing[from] {
			result = append(result, projection.Edge{Kind: dependsOn, FromID: from, ToID: to})
		}
	}
	return result
}

func stringList(value any) []string {
	switch values := value.(type) {
	case []string:
		return slices.Clone(values)
	case []any:
		result := make([]string, len(values))
		for i, item := range values {
			result[i], _ = item.(string)
		}
		return result
	default:
		return nil
	}
}
