package gate

import (
	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/store"
)

// CollectionFamily identifies one operator-owned mapping from committed events
// to the full keys of the collections they changed.
type CollectionFamily struct {
	changedKeys func(e codec.Event) []string
}

// NewCollectionFamily constructs a family to share across all of its declarations.
func NewCollectionFamily(changedKeys func(e codec.Event) []string) *CollectionFamily {
	return &CollectionFamily{changedKeys: changedKeys}
}

// Collection declares full keys in a collection family.
func (r *ReadSet) Collection(family *CollectionFamily, keys ...string) {
	if len(keys) == 0 {
		return
	}
	r.recorded += len(keys)
	if r.collections == nil {
		r.collections = make(map[*CollectionFamily]map[string]struct{})
	}
	declared := r.collections[family]
	if declared == nil {
		declared = make(map[string]struct{}, len(keys))
		r.collections[family] = declared
	}
	for _, key := range keys {
		declared[key] = struct{}{}
	}
}

func (r *ReadSet) collectionConflicts(s *store.Store, head store.TrustedHead) ([]any, error) {
	if len(r.collections) == 0 || r.base == head.Revision {
		return nil, nil
	}
	// The admission transaction holds the SQLite write reservation across
	// verification and the bounded read, so both see the same committed log.
	if err := s.Verify(&head); err != nil {
		return nil, err
	}
	events, err := s.Events(r.base+1, head.Revision)
	if err != nil {
		return nil, err
	}
	latest := make(map[string]int64)
	for _, event := range events {
		for family, declared := range r.collections {
			for _, key := range family.changedKeys(event) {
				if _, read := declared[key]; read {
					latest[key] = event.Revision
				}
			}
		}
	}
	var conflicts []any
	for key, revision := range latest {
		conflicts = append(conflicts, map[string]any{"key": key, "changed": revision})
	}
	return conflicts, nil
}
