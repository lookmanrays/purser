package effect

import (
	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
)

func (a admission) readIntent(name string, op map[string]any, reads *gate.ReadSet) {
	var intent map[string]any
	switch name {
	case OpEffectRequest:
		intent = object(op, "intent")
	case OpEffectAuthorize:
		effect := a.get(text(op, "effect"), "Effect")
		intent = object(effect, "intent")
		if intent != nil {
			a.readRef(effect, intent, reads)
		}
	}
	if intent == nil {
		return
	}
	workID := text(intent, "work")
	reads.Record(workID)
	reads.Record(text(intent, "assignment"))
	reads.Record(text(intent, "grant"))
	row, _ := a.Projection.Record(workID)
	if row.Kind != "WorkItem" {
		return
	}
	if slot := slotOf(row.Fields, text(intent, "slot")); slot != nil {
		id := text(slot, "effect")
		reads.Record(id)
		if id != intent["effect"] {
			former, _ := a.Projection.Record(id)
			if old := object(former.Fields, "intent"); old != nil {
				reads.Record(text(old, "grant"))
				reads.Record(text(old, "assignment"))
			}
		}
	}
	for _, support := range a.view.Graph().Supports(workID) {
		reads.Record(support)
	}
	if result := text(row.Fields, "result"); result != "" {
		reads.Record(result)
	}
}

func (a admission) readRef(effect, intent map[string]any, reads *gate.ReadSet) {
	key := "git_ref:" + text(effect, "repository_instance") + ":" + text(intent, "resource")
	attempts := make(map[string]bool)
	for _, row := range a.view.RefAttempts(effect) {
		attempts[row.ID] = true
	}

	// The snapshot includes attempts that have already settled. The matching
	// events version the collection without exposing their record IDs.
	family := gate.NewCollectionFamily(func(event codec.Event) []string {
		if event.Type == "EffectDispatchAuthorized" && attempts[text(event.Data, "id")] ||
			event.Type == "GitEffectObserved" && attempts[text(event.Data, "attempt")] {
			return []string{key}
		}
		return nil
	})
	reads.Collection(family, key)
}
