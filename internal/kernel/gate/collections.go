package gate

import (
	"slices"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/store"
)

// Collection records a set read. changed matches events that insert or remove a member.
func (r *ReadSet) Collection(key string, changed func(e codec.Event) bool) {
	r.recorded++
	if r.collections == nil {
		r.collections = make(map[string][]func(codec.Event) bool)
	}
	r.collections[key] = append(r.collections[key], changed)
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
	var conflicts []any
	for key, predicates := range r.collections {
		for _, event := range slices.Backward(events) {
			if slices.ContainsFunc(predicates, func(changed func(codec.Event) bool) bool { return changed(event) }) {
				conflicts = append(conflicts, map[string]any{"key": key, "changed": event.Revision})
				break
			}
		}
	}
	return conflicts, nil
}
