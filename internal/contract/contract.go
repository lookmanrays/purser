// Package contract loads and validates Purser contract documents.
package contract

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"gopkg.in/yaml.v3"

	"github.com/lookmanrays/purser/contracts/format"
)

// Contract is a decoded Purser contract document.
type Contract struct {
	ID      string // the contract key
	Kind    string
	Version int
	Status  string
	Owner   string
	Fields  map[string]any // the whole document as decoded
}

// Error reports one validation failure. Key is the dotted path of the offending key,
// for example functions[2].examples; tests assert Key, never Message.
type Error struct{ Path, Key, Message string }

// Error returns the validation failure.
func (e *Error) Error() string {
	if e.Key != "" {
		return fmt.Sprintf("%s: %s: %s", e.Path, e.Key, e.Message)
	}
	return fmt.Sprintf("%s: %s", e.Path, e.Message)
}

var contractSchema = func() *jsonschema.Schema {
	var doc any
	if err := json.Unmarshal(format.ContractV1Schema, &doc); err != nil {
		panic(err)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	c.RegisterFormat(&jsonschema.Format{Name: "purser-nonblank", Validate: validateNonblank})
	const url = "purser://format/contract-v1.schema.json"
	if err := c.AddResource(url, doc); err != nil {
		panic(err)
	}
	sch, err := c.Compile(url)
	if err != nil {
		panic(err)
	}
	return sch
}()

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

// Load decodes and validates the contract at the given path.
func Load(path string) (*Contract, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read contract %s: %w", path, err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var root, extra any
	if err := dec.Decode(&root); err != nil {
		return nil, &Error{Path: path, Message: fmt.Sprintf("invalid YAML: %v", err)}
	}
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, &Error{Path: path, Message: "unexpected trailing YAML document"}
	}
	fields, ok := root.(map[string]any)
	if !ok {
		return nil, &Error{Path: path, Message: "contract root must be a YAML mapping"}
	}
	norm, badKey, err := normalize(root, nil)
	if err != nil {
		return nil, &Error{Path: path, Key: badKey, Message: err.Error()}
	}
	if err := contractSchema.Validate(norm); err != nil {
		if verr, ok := errors.AsType[*jsonschema.ValidationError](err); ok {
			tokens, msg := leafViolation(verr, nil)
			return nil, &Error{Path: path, Key: formatKey(tokens), Message: msg}
		}
		return nil, &Error{Path: path, Message: err.Error()}
	}
	version, _ := fields["version"].(int)
	return &Contract{
		ID: fields["contract"].(string), Kind: fields["kind"].(string),
		Version: version, Status: fields["status"].(string),
		Owner: fields["owner"].(string), Fields: fields,
	}, nil
}

// Digest returns the lowercase hex SHA-256 of the file's exact bytes.
func Digest(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read contract %s: %w", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func normalize(v any, loc []string) (any, string, error) {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			nv, badKey, err := normalize(val, append(loc, k))
			if err != nil {
				return nil, badKey, err
			}
			out[k] = nv
		}
		return out, "", nil
	case map[any]any:
		return nil, formatKey(loc), errors.New("mapping keys must be strings")
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			nv, badKey, err := normalize(val, append(loc, strconv.Itoa(i)))
			if err != nil {
				return nil, badKey, err
			}
			out[i] = nv
		}
		return out, "", nil
	case time.Time:
		return x.Format(time.RFC3339Nano), "", nil
	default:
		return v, "", nil
	}
}

func leafViolation(verr *jsonschema.ValidationError, parentLoc []string) ([]string, string) {
	loc := parentLoc
	if len(verr.InstanceLocation) > 0 {
		loc = verr.InstanceLocation
	}
	if pn, ok := verr.ErrorKind.(*kind.PropertyNames); ok {
		if len(loc) == 0 && strings.HasSuffix(verr.SchemaURL, "/properties/errors/propertyNames") {
			loc = []string{"errors"}
		}
		out := append(slices.Clone(loc), pn.Property)
		if len(verr.Causes) > 0 {
			return out, verr.Causes[0].Error()
		}
		return out, verr.Error()
	}
	if len(verr.Causes) > 0 {
		best := verr.Causes[0]
		if _, isOneOf := verr.ErrorKind.(*kind.OneOf); isOneOf {
			for _, c := range verr.Causes[1:] {
				if len(c.Causes) < len(best.Causes) {
					best = c
				}
			}
		}
		return leafViolation(best, loc)
	}
	out := slices.Clone(loc)
	switch k := verr.ErrorKind.(type) {
	case *kind.Required:
		out = append(out, k.Missing[0])
	case *kind.AdditionalProperties:
		out = append(out, k.Properties[0])
	}
	return out, verr.Error()
}

func formatKey(tokens []string) string {
	var b strings.Builder
	for i, tok := range tokens {
		if i > 0 && tok != "" && strings.Trim(tok, "0123456789") == "" {
			b.WriteString("[" + tok + "]")
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(tok)
	}
	return b.String()
}
