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
	"math/big"
	"os"
	"slices"
	"strconv"
	"strings"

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
	must := func(err error) {
		if err != nil {
			panic(err)
		}
	}
	must(json.Unmarshal(format.ContractV1Schema, &doc))
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	const url = "purser://format/contract-v1.schema.json"
	must(c.AddResource(url, doc))
	sch, err := c.Compile(url)
	must(err)
	return sch
}()

// Load decodes and validates the contract at the given path.
func Load(path string) (*Contract, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read contract %s: %w", path, err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var doc, extra yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return nil, &Error{Path: path, Message: fmt.Sprintf("invalid YAML: %v", err)}
	}
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, &Error{Path: path, Message: "unexpected trailing YAML document"}
	}
	var root any
	_ = doc.Decode(&root)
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
	version, err := exactVersion(&doc)
	if err != nil {
		return nil, &Error{Path: path, Key: "version", Message: err.Error()}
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

func exactVersion(doc *yaml.Node) (int, error) {
	m := doc.Content[0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == "version" {
			s := strings.ReplaceAll(m.Content[i+1].Value, "_", "")
			if r, ok := new(big.Rat).SetString(s); ok && r.IsInt() {
				if v, err := strconv.ParseInt(r.Num().String(), 10, 0); err == nil && v >= 1 {
					return int(v), nil
				}
			}
			return 0, errors.New("version must be an exact positive Go int")
		}
	}
	return 0, errors.New("missing version")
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
