package effect

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/projection"
)

var effectEvents = []struct {
	name, fields string
	apply        func(*effectEdit) error
}{
	{"EffectRequired", "work slot repository repository_instance resource paths", (*effectEdit).require},
	{"GrantIssued", "work slot repository resource paths grantee assignment generation expires_at principal", (*effectEdit).issue},
	{"GrantRevoked", "principal in_flight", (*effectEdit).revoke},
	{"EffectIntentBound", "intent repository_instance changed_paths", (*effectEdit).bind},
	{"EffectDispatchAuthorized", "effect broker authorized_at", (*effectEdit).dispatch},
	{"GitEffectObserved", "effect attempt observer state reason artifact_sha256", (*effectEdit).observe},
}

// RegisterEvents installs the six version-one effect reducers on reg.
func RegisterEvents(reg *projection.Registry) error {
	for _, event := range effectEvents {
		keys := strings.Fields("id commitment " + event.fields)
		if err := reg.Register(event.name, 1, reduceEffectEvent(event.name, keys, event.apply)); err != nil {
			return err
		}
	}
	return nil
}

// effectEdit owns the copied record slice and each field map it changes.
type effectEdit struct {
	projection.Projection
	changes         projection.Changes
	revision        int64
	name, id, scope string
	principal       string
	attrs           map[string]any
}

func reduceEffectEvent(name string, keys []string, apply func(*effectEdit) error) projection.Reducer {
	return func(p projection.Projection, data map[string]any, revision, _ int64) (projection.Projection, projection.Changes, error) {
		edit := effectEdit{Projection: p, name: name, revision: revision}
		if err := edit.validate(keys, data); err != nil {
			return p, projection.Changes{}, err
		}
		edit.id, edit.scope = data["id"].(string), data["commitment"].(string)
		commitment, found := edit.get(edit.scope, "Commitment")
		principal, ok := commitment["principal"].(string)
		if !found || !ok {
			return p, projection.Changes{}, edit.invalid("invalid commitment or principal")
		}
		edit.principal = principal
		edit.attrs = pick(data, keys[2:]...)
		edit.Records = slices.Clone(p.Records)
		if err := apply(&edit); err != nil {
			return p, projection.Changes{}, err
		}
		return edit.Projection, edit.changes, nil
	}
}

var hash = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (e *effectEdit) validate(keys []string, data map[string]any) error {
	if len(data) != len(keys) {
		return e.invalid("unexpected number of fields")
	}
	for _, key := range keys {
		value, found := data[key]
		if !found {
			return e.invalid("missing field " + key)
		}
		s, _ := value.(string)
		switch key {
		case "id", "commitment", "work", "slot", "repository", "assignment", "effect", "attempt":
			if !codec.ValidID(s) {
				return e.invalid("invalid ID in " + key)
			}
		case "repository_instance", "artifact_sha256":
			if !hash.MatchString(s) {
				return e.invalid("invalid hash in " + key)
			}
		case "paths", "changed_paths":
			paths, ok := stringList(value)
			if !ok || !gate.ValidGitPaths(paths) || key == "paths" && len(paths) == 0 {
				return e.invalid("invalid " + key)
			}
		case "resource":
			if !gate.ValidBranch(s) {
				return e.invalid("invalid branch in " + key)
			}
		case "expires_at", "authorized_at":
			if _, err := codec.ParseTime(s); err != nil {
				return fmt.Errorf("%w: %w", e.invalid("invalid "+key), err)
			}
		}
	}
	return nil
}

func (e *effectEdit) invalid(detail string) error {
	return &codec.Error{Code: "integrity_error", Revision: e.revision, Detail: e.name + ": " + detail}
}

func (e *effectEdit) get(id, kind string) (map[string]any, bool) {
	row, found := e.Record(id)
	return row.Fields, found && row.Kind == kind && row.Commitment == e.scope && row.Fields != nil
}

func (e *effectEdit) put(id, kind string, values map[string]any, create bool) error {
	i, found := slices.BinarySearchFunc(e.Records, id, func(row projection.Record, id string) int {
		return cmp.Compare(row.ID, id)
	})
	if create {
		if found {
			return e.invalid("duplicate record " + id)
		}
		row := projection.Record{ID: id, Kind: kind, Commitment: e.scope, Changed: e.revision, Fields: values}
		e.Records = slices.Insert(e.Records, i, row)
	} else {
		if !found || e.Records[i].Kind != kind || e.Records[i].Commitment != e.scope {
			return e.invalid("invalid " + kind + " record " + id)
		}
		row := &e.Records[i]
		row.Fields = maps.Clone(row.Fields)
		maps.Copy(row.Fields, values)
		row.Changed = e.revision
	}
	e.changes.Records = append(e.changes.Records, id)
	return nil
}

func (e *effectEdit) workSlots(work string) (map[string]any, bool) {
	fields, found := e.get(work, "WorkItem")
	value, exists := fields["effect_slots"]
	slots, ok := value.(map[string]any)
	return slots, found && (!exists || ok)
}

func (e *effectEdit) setSlot(work, id string, slots, policy map[string]any) error {
	updated := make(map[string]any, len(slots)+1)
	maps.Copy(updated, slots)
	updated[id] = policy
	return e.put(work, "WorkItem", map[string]any{"effect_slots": updated}, false)
}

func pick(m map[string]any, keys ...string) map[string]any {
	result := make(map[string]any, len(keys))
	for _, key := range keys {
		result[key] = m[key]
	}
	return result
}

func stringList(v any) ([]string, bool) {
	items, ok := v.([]any)
	if !ok {
		return nil, false
	}
	values := make([]string, len(items))
	for i, item := range items {
		s, ok := item.(string)
		if !ok {
			return nil, false
		}
		values[i] = s
	}
	return values, true
}

func pathsSubset(value, ceiling any) bool {
	paths, ok := value.([]any)
	allowed, valid := stringList(ceiling)
	if !ok || !valid {
		return false
	}
	set := make(map[string]struct{}, len(allowed))
	for _, path := range allowed {
		set[path] = struct{}{}
	}
	for _, path := range paths {
		s, _ := path.(string) // Event paths have already passed validation.
		if _, found := set[s]; !found {
			return false
		}
	}
	return true
}
