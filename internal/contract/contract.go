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
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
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
	if s, ok := v.(string); ok {
		for _, r := range s {
			if !unicode.IsSpace(r) && (r < 0x1c || r > 0x1f) {
				return nil
			}
		}
		return errors.New("blank string")
	}
	return nil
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
	if badKey, err := checkStringKeys(root, nil); err != nil {
		return nil, &Error{Path: path, Key: badKey, Message: err.Error()}
	}
	if err := contractSchema.Validate(fields); err != nil {
		if verr, ok := errors.AsType[*jsonschema.ValidationError](err); ok {
			tokens, msg := leafViolation(verr, nil)
			return nil, &Error{Path: path, Key: formatKey(tokens), Message: msg}
		}
		return nil, &Error{Path: path, Message: err.Error()}
	}
	var version int
	if i, ok := fields["version"].(int); ok {
		version = i
	} else if f, ok := fields["version"].(float64); ok && math.Trunc(f) == f && f >= 1 && f < (1<<63) {
		version = int(f)
	} else {
		return nil, &Error{Path: path, Key: "version", Message: "version cannot be represented as positive Go int"}
	}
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

func checkStringKeys(v any, loc []string) (string, error) {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if bad, err := checkStringKeys(val, append(loc, k)); err != nil {
				return bad, err
			}
		}
	case map[any]any:
		return formatKey(loc), errors.New("mapping keys must be strings")
	case []any:
		for i, val := range x {
			if bad, err := checkStringKeys(val, append(loc, strconv.Itoa(i))); err != nil {
				return bad, err
			}
		}
	}
	return "", nil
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
		return append(slices.Clone(loc), pn.Property), verr.Error()
	}
	if len(verr.Causes) > 0 {
		return leafViolation(verr.Causes[0], loc)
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
