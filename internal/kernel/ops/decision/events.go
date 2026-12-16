package decision

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/impact"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/view"
)

func (o operation) reduce(p projection.Projection, data map[string]any, revision, _ int64) (projection.Projection, projection.Changes, error) {
	id, scope := text(data, "id"), text(data, "commitment")
	graph := impact.New(p)
	if !exact(data, "id commitment "+o.fields+o.eventOnly) || !o.valid(data) ||
		o.name == OpDecisionOpine && !nonblank(text(data, "author")) ||
		scoped(p, scope, scope, "Commitment").ID == "" || o.check(p, graph, data, "") != "" {
		return p, projection.Changes{}, invalidEvent(revision, o.event)
	}

	e := eventEdit{Projection: p, revision: revision}
	e.Records, e.Edges = slices.Clone(p.Records), slices.Clone(p.Edges)
	values := maps.Clone(data)
	delete(values, "id")
	delete(values, "commitment")
	row := projection.Record{ID: id, Kind: o.recordKind, Commitment: scope, Fields: values}
	switch o.name {
	case OpAssumptionCreate:
		values["state"], values["causes"], values["affected"] = "held", []any{}, []any{}
	case OpDecisionRecord:
		values["state"], values["effective_revision"], values["causes"] = "effective", revision, []any{}
		for _, support := range data["support"].([]any) {
			e.edge(id, support.(string), true)
		}
		if previous := text(data, "supersedes"); previous != "" {
			e.write(record(p, previous), map[string]any{"state": "superseded", "superseded_by": id})
			for i, edge := range e.Edges {
				if edge.Kind == dependsOn && edge.ToID == previous {
					edge.Changed = revision
					e.changes.Removed = append(e.changes.Removed, edge)
					edge.ToID = id
					e.Edges[i] = edge
					e.changes.Edges = append(e.changes.Edges, edge)
					e.write(record(p, edge.FromID), nil)
				}
			}
		}
	case OpAssumptionObserve:
		premise := text(data, "assumption")
		assumption := record(p, premise)
		digest := text(data, "artifact_sha256")
		if data["observer"] != assumption.Fields["observer"] || len(digest) != 64 || strings.Trim(digest, "0123456789abcdef") != "" {
			return p, projection.Changes{}, invalidEvent(revision, o.event)
		}
		if data["finding"] == "contradicts" && assumption.Fields["state"] == "held" {
			e.invalidate(p, graph, premise, id)
		}
	case OpDependencyAdd, OpDependencyRemove:
		support := text(data, "support")
		e.edge(id, support, o.name == OpDependencyAdd)
		e.write(record(p, id), nil)
		before := view.New(p)
		parents := make(map[string]bool)
		for _, edge := range p.Edges {
			if edge.Kind == "child_of" {
				parents[edge.ToID] = true
			}
		}
		for _, item := range append(graph.Affected(id), id) {
			dependent := record(p, item)
			f := dependent.Fields
			if text(f, "assignment") != "" || f["state"] == "closed" || len(graph.Acquired(item)) != 0 {
				e.stale(dependent, support)
			} else if f["coverage"] != nil || parents[item] {
				outcome, err := before.Outcome(item)
				if err != nil {
					return p, projection.Changes{}, err
				}
				if outcome != "" {
					e.stale(dependent, support)
				}
			}
		}
	}
	if row.Kind != "" {
		e.write(row, nil)
	}
	slices.SortFunc(e.Edges, compareEdge)
	return e.Projection, e.changes, nil
}

func (e *eventEdit) invalidate(p projection.Projection, graph *impact.Graph, premise, cause string) {
	affected := graph.Affected(premise)
	ids, edges := make([]any, 0, len(affected)), []any{}
	for _, id := range affected {
		ids = append(ids, id)
		for _, support := range graph.Outgoing(id) {
			if _, reached := slices.BinarySearch(affected, support); reached || support == premise {
				edges = append(edges, map[string]any{"kind": dependsOn, "from_id": id, "to_id": support})
			}
		}
		row := record(p, id)
		if row.Kind == "Decision" {
			e.write(row, map[string]any{"state": "reconsidering", "causes": withCause(row, cause)})
		} else {
			e.stale(row, cause)
		}
	}
	e.write(record(p, premise), map[string]any{"state": "invalidated", "causes": []any{cause}, "affected": ids, "impact_edges": edges})
}

func invalidEvent(revision int64, event string) error {
	return &codec.Error{Code: "integrity_error", Revision: revision, Detail: "invalid " + event}
}

type eventEdit struct {
	projection.Projection
	revision int64
	changes  projection.Changes
}

func (e *eventEdit) write(row projection.Record, fields map[string]any) {
	row.Changed = e.revision
	row.Fields = maps.Clone(row.Fields)
	maps.Copy(row.Fields, fields)
	if i, found := slices.BinarySearchFunc(e.Records, row, func(a, b projection.Record) int { return cmp.Compare(a.ID, b.ID) }); found {
		e.Records[i] = row
	} else {
		e.Records = slices.Insert(e.Records, i, row)
	}
	e.changes.Records = append(e.changes.Records, row.ID)
}

func record(p projection.Projection, id string) projection.Record {
	row, _ := p.Record(id)
	return row
}

func withCause(row projection.Record, cause string) []any {
	prior, _ := row.Fields["causes"].([]any)
	return slices.Compact(sortedText(append(slices.Clone(prior), cause)))
}

func (e *eventEdit) stale(row projection.Record, cause string) {
	e.write(row, map[string]any{"state": "stale", "causes": withCause(row, cause), "closed_outcome": nil, "accepted_outcome": nil})
}

func compareEdge(a, b projection.Edge) int {
	return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.FromID, b.FromID), cmp.Compare(a.ToID, b.ToID))
}

func (e *eventEdit) edge(from, to string, add bool) {
	edge := projection.Edge{Kind: dependsOn, FromID: from, ToID: to, Changed: e.revision}
	if add {
		e.Edges = append(e.Edges, edge)
		e.changes.Edges = append(e.changes.Edges, edge)
	} else {
		e.Edges = slices.DeleteFunc(e.Edges, func(other projection.Edge) bool { return compareEdge(other, edge) == 0 })
		e.changes.Removed = append(e.changes.Removed, edge)
	}
}
