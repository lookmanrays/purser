package view

import (
	"slices"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/impact"
	"github.com/lookmanrays/purser/internal/kernel/projection"
)

// Reason identifies a reason and the records that explain it.
type Reason struct {
	Code string
	Refs []string
}

// Basis is the canonical outcome basis.
type Basis map[string]any

// View derives work outcomes and closure from one immutable projection.
type View struct {
	records     map[string]projection.Record
	graph       *impact.Graph
	children    map[string][]string
	obligations map[string][]string
	evidence    map[string][]string
}

// New constructs a view of p.
func New(p projection.Projection) *View {
	v := &View{
		records:     make(map[string]projection.Record, len(p.Records)),
		graph:       impact.New(p),
		children:    make(map[string][]string),
		obligations: make(map[string][]string),
		evidence:    make(map[string][]string),
	}
	for _, row := range p.Records {
		v.records[row.ID] = row
		switch row.Kind {
		case "WorkItem":
			if parent := text(row.Fields, "parent"); parent != "" {
				v.children[parent] = append(v.children[parent], row.ID)
			}
		case "Obligation":
			key := text(row.Fields, "work")
			v.obligations[key] = append(v.obligations[key], row.ID)
		case "Evidence":
			key := text(row.Fields, "run")
			v.evidence[key] = append(v.evidence[key], row.ID)
		}
	}
	for _, index := range []map[string][]string{v.children, v.obligations, v.evidence} {
		for _, ids := range index {
			slices.Sort(ids)
		}
	}
	return v
}

// Graph returns the support graph of the projection.
func (v *View) Graph() *impact.Graph { return v.graph }

func (v *View) fields(id string) map[string]any { return v.records[id].Fields }

func text(fields map[string]any, key string) string {
	str, _ := fields[key].(string)
	return str
}

// Basis returns the current basis, including partial witnesses for blocked work.
func (v *View) Basis(workID string) (Basis, error) {
	out := v.evaluate(workID, make(map[string]evaluation))
	return out.basis, out.err
}

// Outcome returns the digest of the current eligible outcome, or "" if blocked.
func (v *View) Outcome(workID string) (string, error) {
	out := v.evaluate(workID, make(map[string]evaluation))
	return out.digest, out.err
}

// Closable reports outcome eligibility and the reasons that block it.
func (v *View) Closable(workID string, _ time.Time) (bool, []Reason) {
	out := v.evaluate(workID, make(map[string]evaluation))
	return out.digest != "", out.reasons
}

// Closed reports whether the recorded closure agrees with the current outcome.
func (v *View) Closed(workID string) bool {
	_, closed := v.closedOutcome(workID, make(map[string]evaluation))
	return closed
}

func (v *View) closedOutcome(id string, evaluated map[string]evaluation) (string, bool) {
	row := v.records[id]
	if row.Kind != "WorkItem" || row.Fields["state"] != "closed" {
		return "", false
	}
	out := v.evaluate(id, evaluated)
	root := v.fields(row.Commitment)["root"] == id
	return out.digest, out.digest != "" && row.Fields["closed_outcome"] == out.digest &&
		(!root || row.Fields["accepted_outcome"] == out.digest)
}

func (v *View) evaluate(id string, evaluated map[string]evaluation) evaluation {
	if out, found := evaluated[id]; found {
		return out
	}
	if v.records[id].Kind != "WorkItem" {
		return evaluation{err: &codec.Error{Code: "not_found", Detail: "work " + id}}
	}
	// A back edge cannot supply a qualifying closed child. The reducers
	// construct acyclic trees, but a synthetic projection can contain a cycle.
	evaluated[id] = evaluation{}
	out := v.evaluateWork(id, evaluated)
	evaluated[id] = out
	return out
}
