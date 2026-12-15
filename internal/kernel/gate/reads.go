package gate

import (
	"cmp"
	"maps"
	"slices"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/store"
)

// ReadSet tracks the committed versions an operator's reads must agree with.
type ReadSet struct {
	base        int64
	versions    map[string]int64
	collections map[string][]func(codec.Event) bool
	recorded    int // Counts declarations, including repeat reads of the same key.
}

// Record declares a dependency on a record.
func (r *ReadSet) Record(id string) {
	r.recorded++
	if r.versions == nil {
		r.versions = make(map[string]int64)
	}
	r.versions[id] = r.base
}

// Absent declares a dependency on an ID still being unreserved.
func (r *ReadSet) Absent(id string) { r.Record(id) }

func conflicts(p projection.Projection, versions map[string]int64) []any {
	var changed []any
	for _, id := range slices.Sorted(maps.Keys(versions)) {
		if row, ok := p.Record(id); ok && row.Changed > versions[id] {
			changed = append(changed, map[string]any{"key": id, "changed": row.Changed})
		}
	}
	return changed
}

func (r *ReadSet) rejection(t Tentative, maskForeign bool, s *store.Store, head store.TrustedHead) (*Rejection, error) {
	if maskForeign {
		for id := range r.versions {
			if row, ok := t.Projection.Record(id); ok && row.Commitment != t.Commitment {
				return &Rejection{Code: "not_found"}, nil
			}
		}
	}
	changed := conflicts(t.Projection, r.versions)
	collections, err := r.collectionConflicts(s, head)
	if err != nil {
		return nil, err
	}
	if len(collections) != 0 {
		changed = append(changed, collections...)
		slices.SortStableFunc(changed, func(a, b any) int {
			return cmp.Compare(a.(map[string]any)["key"].(string), b.(map[string]any)["key"].(string))
		})
	}
	if len(changed) != 0 {
		return &Rejection{Code: "stale_base", Details: map[string]any{"conflicts": changed}}, nil
	}
	return nil, nil
}
