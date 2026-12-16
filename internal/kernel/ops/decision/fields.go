package decision

import (
	"slices"
	"strings"
	"unicode"

	"github.com/lookmanrays/purser/internal/kernel/codec"
)

func text(data map[string]any, key string) string {
	s, _ := data[key].(string)
	return s
}

func nonblank(s string) bool {
	return strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r >= '\x1c' && r <= '\x1f' }) != ""
}

func exact(data map[string]any, fields string) bool {
	keys := strings.Fields(fields)
	if len(data) != len(keys) {
		return false
	}
	for _, key := range keys {
		if _, ok := data[key]; !ok {
			return false
		}
	}
	return codec.ValidID(text(data, "id"))
}

func uniqueText(value any, valid func(string) bool) map[string]bool {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		s, _ := item.(string)
		if !valid(s) || seen[s] {
			return nil
		}
		seen[s] = true
	}
	return seen
}

func validDecision(data map[string]any) bool {
	support := uniqueText(data["support"], codec.ValidID)
	triggers := uniqueText(data["triggers"], codec.ValidID)
	for key := range triggers {
		if !support[key] {
			return false
		}
	}
	return support != nil && triggers != nil &&
		uniqueText(data["alternatives"], nonblank)[text(data, "choice")] &&
		nonblank(text(data, "rationale")) &&
		(data["supersedes"] == nil || codec.ValidID(text(data, "supersedes")))
}

func sortedText(items []any) []any {
	slices.SortFunc(items, func(a, b any) int { return strings.Compare(a.(string), b.(string)) })
	return items
}
