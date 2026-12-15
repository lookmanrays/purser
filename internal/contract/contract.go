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
	err := json.Unmarshal(format.ContractV1Schema, &doc)
	c := jsonschema.NewCompiler()
	if err == nil {
		err = c.AddResource("purser://format/contract-v1.schema.json", doc)
	}
	var sch *jsonschema.Schema
	if err == nil {
		sch, err = c.Compile("purser://format/contract-v1.schema.json")
	}
	if err != nil {
		panic(err)
	}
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
	var ver *yaml.Node
	if len(doc.Content) > 0 {
		var badKey, msg string
		if badKey, msg, ver = inspectYAML(doc.Content[0], nil, map[*yaml.Node]bool{}, map[*yaml.Node]bool{}, true); msg != "" {
			return nil, &Error{Path: path, Key: badKey, Message: msg}
		}
	}
	var root any
	if err := doc.Decode(&root); err != nil {
		return nil, &Error{Path: path, Message: fmt.Sprintf("invalid YAML: %v", err)}
	}
	fields, ok := root.(map[string]any)
	if !ok {
		return nil, &Error{Path: path, Message: "contract root must be a YAML mapping"}
	}
	version, err := exactVersion(ver, fields)
	if err != nil {
		return nil, &Error{Path: path, Key: "version", Message: err.Error()}
	}
	if err := contractSchema.Validate(fields); err != nil {
		if verr, ok := errors.AsType[*jsonschema.ValidationError](err); ok {
			tokens, msg := leafViolation(verr, nil)
			return nil, &Error{Path: path, Key: formatKey(tokens), Message: msg}
		}
		return nil, &Error{Path: path, Message: err.Error()}
	}
	return &Contract{ID: fields["contract"].(string), Kind: fields["kind"].(string), Version: version, Status: fields["status"].(string), Owner: fields["owner"].(string), Fields: fields}, nil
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

func deref(n *yaml.Node) *yaml.Node {
	for seen := map[*yaml.Node]bool{}; n != nil && n.Kind == yaml.AliasNode && !seen[n]; n = n.Alias {
		seen[n] = true
	}
	return n
}

func inspectYAML(n *yaml.Node, loc []string, seen, memo map[*yaml.Node]bool, atRoot bool) (string, string, *yaml.Node) {
	n = deref(n)
	if seen[n] {
		return formatKey(loc), "cyclic YAML alias", nil
	}
	if n == nil || (!atRoot && memo[n]) {
		return "", "", nil
	}
	seen[n] = true
	defer delete(seen, n)
	if !atRoot {
		memo[n] = true
	}
	switch n.Kind {
	case yaml.ScalarNode:
		if n.ShortTag() == "!!float" && (strings.HasSuffix(strings.ToLower(n.Value), "nan") || strings.HasSuffix(strings.ToLower(n.Value), "inf")) {
			return formatKey(loc), "non-finite float is not valid JSON", nil
		}
		var v any
		if err := n.Decode(&v); err != nil {
			return formatKey(loc), err.Error(), nil
		}
	case yaml.SequenceNode:
		var fv *yaml.Node
		for i, c := range n.Content {
			cl := loc
			if !atRoot {
				cl = append(slices.Clip(loc), strconv.Itoa(i))
			}
			if k, m, v := inspectYAML(c, cl, seen, memo, atRoot); m != "" {
				return k, m, nil
			} else if fv == nil {
				fv = v
			}
		}
		return "", "", fv
	case yaml.MappingNode:
		keys := make(map[string]bool, len(n.Content)/2)
		var dv, mv *yaml.Node
		for i := 0; i+1 < len(n.Content); i += 2 {
			kn := deref(n.Content[i])
			if kn == nil || kn.Kind != yaml.ScalarNode || (kn.ShortTag() != "!!str" && (kn.ShortTag() != "!!merge" || kn.Value != "<<")) {
				return formatKey(loc), "mapping keys must be strings", nil
			}
			id := kn.ShortTag() + "\x00" + kn.Value
			if keys[id] {
				return formatKey(append(slices.Clip(loc), kn.Value)), "duplicate mapping key", nil
			}
			keys[id] = true
			if kn.ShortTag() == "!!merge" {
				val := n.Content[i+1]
				if d := deref(val); (val.Kind != yaml.MappingNode && (val.Kind != yaml.AliasNode || d == nil || d.Kind != yaml.MappingNode)) &&
					(val.Kind != yaml.SequenceNode || slices.ContainsFunc(val.Content, func(c *yaml.Node) bool {
						dc := deref(c)
						return c.Kind != yaml.MappingNode && (c.Kind != yaml.AliasNode || dc == nil || dc.Kind != yaml.MappingNode)
					})) {
					return formatKey(loc), "map merge requires map or sequence of maps", nil
				}
				if k, m, v := inspectYAML(val, loc, seen, memo, atRoot); m != "" {
					return k, m, nil
				} else if mv == nil {
					mv = v
				}
				continue
			}
			if atRoot && kn.Value == "version" {
				dv = deref(n.Content[i+1])
			}
			if k, m, _ := inspectYAML(n.Content[i+1], append(slices.Clip(loc), kn.Value), seen, memo, false); m != "" {
				return k, m, nil
			}
		}
		if dv != nil {
			mv = dv
		}
		return "", "", mv
	}
	return "", "", nil
}

func exactVersion(vn *yaml.Node, fields map[string]any) (int, error) {
	if vn == nil || vn.Kind != yaml.ScalarNode || (vn.ShortTag() != "!!int" && vn.ShortTag() != "!!float") {
		return 0, nil
	}
	s := strings.ReplaceAll(vn.Value, "_", "")
	v, err := strconv.ParseInt(s, 0, 0)
	if err != nil && vn.ShortTag() == "!!float" && !strings.Contains(s, "/") {
		if r, ok := new(big.Rat).SetString(s); ok && r.IsInt() {
			v, err = strconv.ParseInt(r.Num().String(), 10, 0)
		}
	}
	if err != nil || v < 1 {
		return 0, errors.New("version must be an exact positive Go int")
	}
	fields["version"] = int(v)
	return int(v), nil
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
