package work

import (
	"regexp"

	"github.com/lookmanrays/purser/internal/kernel/codec"
)

var contractRef = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]*@v[0-9]+$`)

func exactFields(fields map[string]any, keys ...string) bool {
	if len(fields) != len(keys) {
		return false
	}
	for _, key := range keys {
		if _, ok := fields[key]; !ok {
			return false
		}
	}
	return true
}

func validSpec(value any) bool {
	spec, _ := value.(map[string]any)
	if !exactFields(spec, "kind", "implements", "tier", "scope", "reuse", "tests", "budget") {
		return false
	}
	switch spec["kind"] {
	case "feature", "module", "function", "wiring", "spike":
	default:
		return false
	}
	switch spec["tier"] {
	case "architect", "lead", "implementer", "tool":
	default:
		return false
	}
	if ref := spec["implements"]; ref != nil {
		s, _ := ref.(string)
		if !contractRef.MatchString(s) {
			return false
		}
	}
	scope, _ := spec["scope"].(map[string]any)
	budget, _ := spec["budget"].(map[string]any)
	if !exactFields(scope, "write", "read") || !exactFields(budget, "diff_lines", "files", "attempts") {
		return false
	}
	for _, value := range budget {
		n, ok := value.(int64)
		if !ok || n < 0 || n > 1<<53-1 {
			return false
		}
	}
	return validSpecList(scope["write"], false) && validSpecList(scope["read"], false) &&
		validSpecList(spec["reuse"], false) && validSpecList(spec["tests"], true)
}

func validSpecList(value any, ids bool) bool {
	items, ok := value.([]any)
	if !ok {
		return false
	}
	for _, item := range items {
		s, _ := item.(string)
		if s == "" || ids && !codec.ValidID(s) {
			return false
		}
	}
	return true
}
