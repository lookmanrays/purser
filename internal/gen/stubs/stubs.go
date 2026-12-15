// Package stubs generates stubs, doc comments, test skeletons and import-rule fragments.
package stubs

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/lookmanrays/purser/internal/contract"
)

// Owner says who owns a generated file.
type Owner string

const (
	// Generated files carry the DO NOT EDIT header and are rewritten on every run.
	Generated Owner = "generated"
	// Author files are test skeletons. Callers write them only when absent.
	Author Owner = "author"
)

// File is one generated file.
type File struct {
	Path  string // relative, slash-separated, starting with the contract's package
	Data  []byte
	Owner Owner
}

// Options configure a run.
type Options struct {
	// ModulePath is the Go module path from go.mod. It prefixes Go allowed_imports entries.
	ModulePath string
}

// Error is a generation failure with a stable code.
type Error struct {
	Code     string // a key of errors below
	Contract string // the contract ID, or the path when the file did not load
	Detail   string
}

// Error returns "<code>: <contract>: <detail>".
func (e *Error) Error() string { return e.Code + ": " + e.Contract + ": " + e.Detail }

func genErr(code, id, detail string) error { return &Error{Code: code, Contract: id, Detail: detail} }

func pick[T any](cond bool, a, b T) T {
	if cond {
		return a
	}
	return b
}

var reAcronym, reCamel = regexp.MustCompile(`(\p{Lu}+)(\p{Lu}\p{Ll})`), regexp.MustCompile(`([\p{Ll}\p{Nd}])(\p{Lu})`)

// Generate reads one contract file and returns its generated files.
func Generate(contractPath string, opts Options) ([]File, error) {
	c, err := contract.Load(contractPath)
	var digest string
	if err == nil {
		digest, err = contract.Digest(contractPath)
	}
	if err != nil {
		return nil, genErr("invalid_contract", contractPath, err.Error())
	}
	if c.Kind != "module" && c.Kind != "function" {
		return nil, genErr("unsupported_kind", c.ID, fmt.Sprintf("kind %q is neither module nor function", c.Kind))
	}
	goSrc, ok := c.Fields["interface"].(map[string]any)["go"].(string)
	if !ok {
		return nil, genErr("unsupported_declaration", c.ID, "only Go interfaces are supported")
	}
	files, err := generateGo(c, digest, goSrc, opts)
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return files, err
}

func contractBase(id string) string { return id[strings.LastIndexByte(id, '.')+1:] }

func nameWords(s string) []string {
	s = reCamel.ReplaceAllString(reAcronym.ReplaceAllString(s, "${1}_${2}"), "${1}_${2}")
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return r == '-' || r == '_' || r == '.' })
}

func toSnake(s string) string { return strings.Join(nameWords(s), "_") }
func toKebab(s string) string { return strings.Join(nameWords(s), "-") }

func toPascal(s string) string {
	words := nameWords(s)
	for i, w := range words {
		r := []rune(w)
		words[i] = strings.ToUpper(string(r[0])) + string(r[1:])
	}
	return strings.Join(words, "")
}

func stringSlice(v any) (out []string) {
	raw, _ := v.([]any)
	for _, item := range raw {
		out = append(out, item.(string))
	}
	return out
}

func renderGoValue(v any) string {
	switch x := v.(type) {
	case nil:
		return "nil"
	case bool, int, int64, uint64:
		return fmt.Sprint(x)
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case []any:
		var parts []string
		for _, item := range x {
			parts = append(parts, renderGoValue(item))
		}
		return "[]any{" + strings.Join(parts, ", ") + "}"
	case map[string]any:
		var parts []string
		for _, k := range slices.Sorted(maps.Keys(x)) {
			parts = append(parts, strconv.Quote(k)+": "+renderGoValue(x[k]))
		}
		return "map[string]any{" + strings.Join(parts, ", ") + "}"
	default:
		return strconv.Quote(fmt.Sprint(x))
	}
}
