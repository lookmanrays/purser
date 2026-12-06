// Package schema validates Purser's wire and record values against embedded JSON Schemas.
package schema

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"unicode"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"

	"github.com/lookmanrays/purser/contracts/records"
	"github.com/lookmanrays/purser/internal/kernel/codec"
)

// ErrUnknownSchema is wrapped by the error Validate returns for a schema
// name that is not embedded.
var ErrUnknownSchema = errors.New("schema: unknown schema name")

// ValidationError reports one violation of a schema.
type ValidationError struct {
	Schema  string // the name passed to Validate
	Pointer string // RFC 6901 pointer into the value
	Message string // human-readable reason
}

// Error returns the validation error's human-readable description.
func (e *ValidationError) Error() string {
	loc := e.Pointer
	if loc == "" {
		loc = "<root>"
	}
	return fmt.Sprintf("schema %s at %s: %s", e.Schema, loc, e.Message)
}

var schemas = compileAll()

func compileAll() map[string]*jsonschema.Schema {
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	c.RegisterFormat(&jsonschema.Format{Name: "purser-time", Validate: validateTime})
	c.RegisterFormat(&jsonschema.Format{Name: "purser-branch", Validate: validateBranch})
	c.RegisterFormat(&jsonschema.Format{Name: "purser-git-path", Validate: validateGitPath})
	c.RegisterFormat(&jsonschema.Format{Name: "purser-rel-path", Validate: validateRelPath})
	c.RegisterFormat(&jsonschema.Format{Name: "purser-nonblank", Validate: validateNonblank})

	entries, err := fs.ReadDir(records.FS, ".")
	if err != nil {
		panic(err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".schema.json") {
			continue
		}
		raw, err := fs.ReadFile(records.FS, e.Name())
		if err != nil {
			panic(err)
		}
		var doc any
		if err := json.Unmarshal(raw, &doc); err != nil {
			panic(fmt.Errorf("%s: %w", e.Name(), err))
		}
		if err := c.AddResource("purser://records/"+e.Name(), doc); err != nil {
			panic(fmt.Errorf("%s: %w", e.Name(), err))
		}
		names = append(names, strings.TrimSuffix(e.Name(), ".schema.json"))
	}
	out := make(map[string]*jsonschema.Schema, len(names))
	for _, name := range names {
		sch, err := c.Compile("purser://records/" + name + ".schema.json")
		if err != nil {
			panic(fmt.Errorf("compile %s: %w", name, err))
		}
		out[name] = sch
	}
	return out
}

// Validate checks value against the named schema.
func Validate(schemaName string, value any) error {
	sch, ok := schemas[schemaName]
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownSchema, schemaName)
	}
	err := sch.Validate(value)
	if err == nil {
		return nil
	}
	verr, ok := errors.AsType[*jsonschema.ValidationError](err)
	if !ok {
		return &ValidationError{Schema: schemaName, Message: err.Error()}
	}
	tokens, msg := leafViolation(verr)
	return &ValidationError{
		Schema:  schemaName,
		Pointer: formatPointer(tokens),
		Message: msg,
	}
}

func leafViolation(verr *jsonschema.ValidationError) ([]string, string) {
	if len(verr.Causes) > 0 {
		switch verr.ErrorKind.(type) {
		case *kind.AnyOf, *kind.OneOf:
			best := verr.Causes[0]
			bestCount := violationCount(best)
			for _, cause := range verr.Causes[1:] {
				if n := violationCount(cause); n < bestCount {
					best, bestCount = cause, n
				}
			}
			return leafViolation(best)
		}
		return leafViolation(verr.Causes[0])
	}
	loc := slices.Clone(verr.InstanceLocation)
	switch k := verr.ErrorKind.(type) {
	case *kind.Required:
		loc = append(loc, k.Missing[0])
	case *kind.DependentRequired:
		loc = append(loc, k.Missing[0])
	case *kind.Dependency:
		loc = append(loc, k.Missing[0])
	case *kind.AdditionalProperties:
		loc = append(loc, k.Properties[0])
	case *kind.PropertyNames:
		loc = append(loc, k.Property)
	}
	return loc, verr.Error()
}

func violationCount(verr *jsonschema.ValidationError) int {
	switch k := verr.ErrorKind.(type) {
	case *kind.Required:
		return len(k.Missing)
	case *kind.DependentRequired:
		return len(k.Missing)
	case *kind.Dependency:
		return len(k.Missing)
	case *kind.AdditionalProperties:
		return len(k.Properties)
	case *kind.AnyOf, *kind.OneOf:
		if len(verr.Causes) == 0 {
			return 1
		}
		best := violationCount(verr.Causes[0])
		for _, cause := range verr.Causes[1:] {
			if n := violationCount(cause); n < best {
				best = n
			}
		}
		return best
	}
	if len(verr.Causes) == 0 {
		return 1
	}
	total := 0
	for _, cause := range verr.Causes {
		total += violationCount(cause)
	}
	return total
}

func formatPointer(tokens []string) string {
	if len(tokens) == 0 {
		return ""
	}
	var b strings.Builder
	for _, tok := range tokens {
		b.WriteByte('/')
		b.WriteString(strings.ReplaceAll(strings.ReplaceAll(tok, "~", "~0"), "/", "~1"))
	}
	return b.String()
}

func validateTime(v any) error {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	_, err := codec.ParseTime(s)
	return err
}

func validateBranch(v any) error {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	if !strings.HasPrefix(s, "refs/heads/") || strings.HasSuffix(s, ".") ||
		strings.Contains(s, "..") || strings.Contains(s, "@{") {
		return errors.New("invalid branch ref")
	}
	for _, part := range strings.Split(s, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return errors.New("invalid branch segment")
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 32 || c == 127 || strings.ContainsRune("~^:?*[\\", rune(c)) {
			return errors.New("invalid branch character")
		}
	}
	return nil
}

func validateGitPath(v any) error {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	if strings.IndexByte(s, 0) >= 0 {
		return errors.New("NUL byte in path")
	}
	for _, part := range strings.Split(s, "/") {
		if part == "" || part == "." || part == ".." {
			return errors.New("invalid path segment")
		}
	}
	return nil
}

func validateRelPath(v any) error {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	if strings.ContainsRune(s, '\\') {
		return errors.New("backslash in path")
	}
	return validateGitPath(s)
}

func validateNonblank(v any) error {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	for _, r := range s {
		if !unicode.IsSpace(r) && (r < 0x1c || r > 0x1f) {
			return nil
		}
	}
	return errors.New("blank string")
}
