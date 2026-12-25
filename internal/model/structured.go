package model

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

func validateRequest(r Request) (*jsonschema.Schema, error) {
	if !validRole(r.Role) || r.Tier == "" || r.MaxTokens <= 0 || !(r.Temperature >= 0 && r.Temperature <= 2) {
		return nil, errors.New("invalid role, tier, max_tokens or temperature")
	}
	if len(r.Messages) == 0 || r.Messages[len(r.Messages)-1].Role != "user" {
		return nil, errors.New("messages must end with a user message")
	}
	for _, m := range r.Messages {
		if m.Role != "user" && m.Role != "assistant" {
			return nil, errors.New("invalid message role")
		}
	}
	if r.Schema == nil {
		return nil, nil
	}
	obj, err := parseObject(r.Schema)
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	c.UseLoader(jsonschema.SchemeURLLoader{})
	const location = "https://purser.invalid/request.schema.json"
	if err := c.AddResource(location, obj); err != nil {
		return nil, err
	}
	sch, err := c.Compile(location)
	if err == nil && (sch.DraftVersion != 2020 || sch.Types != nil && !slices.Contains(sch.Types.ToStrings(), "object")) {
		return nil, errors.New("expected a draft 2020-12 object schema")
	}
	return sch, err
}

func parseObject(raw []byte) (map[string]any, error) {
	if jsontext.Value(raw).IsValid() {
		value, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if obj, ok := value.(map[string]any); ok && err == nil {
			return obj, nil
		}
	}
	return nil, errors.New("expected exactly one JSON object with unique keys")
}

func validateObject(schema *jsonschema.Schema, text string) (map[string]any, error) {
	obj, err := parseObject([]byte(objectBody(strings.TrimSpace(text))))
	if err != nil {
		return nil, err
	}
	if err := schema.Validate(obj); err != nil {
		// Choose the first leaf message in lexical order so repair keys are stable.
		var first string
		for _, issue := range err.(*jsonschema.ValidationError).BasicOutput().Errors {
			if issue.Error == nil {
				continue
			}
			if extra, ok := issue.Error.Kind.(*kind.AdditionalProperties); ok {
				// The validator collects these names in Go map iteration order.
				slices.Sort(extra.Properties)
			}
			message := issue.Error.String()
			if issue.InstanceLocation != "" {
				message = issue.InstanceLocation + ": " + message
			}
			if first == "" || message < first {
				first = message
			}
		}
		if first != "" {
			return nil, errors.New(first)
		}
		return nil, err
	}
	return obj, nil
}

func objectBody(text string) string {
	open, rest, ok := strings.Cut(text, "\n")
	if !ok || len(open) == 0 || (open[0] != '`' && open[0] != '~') {
		return text
	}
	marker := open[:1]
	info := strings.TrimLeft(open, marker)
	length := len(open) - len(info)
	if length < 3 || (marker == "`" && strings.Contains(info, marker)) {
		return text
	}
	end := strings.LastIndexByte(rest, '\n')
	if end < 0 {
		return text
	}
	closing := strings.TrimSpace(rest[end+1:])
	if len(closing) < length || strings.Trim(closing, marker) != "" {
		return text
	}
	return rest[:end]
}
