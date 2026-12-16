package model

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"os"

	"gopkg.in/yaml.v3"
)

// LoadConfig reads config/models.yaml.
func LoadConfig(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("%w: %w", configError(path), err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var root, providers, models, roles yaml.Node
	if err := dec.Decode(&root); err != nil {
		return Config{}, fmt.Errorf("%w: %w", configError(path), err)
	}
	if err := dec.Decode(new(yaml.Node)); err == nil {
		return Config{}, configError("expected exactly one YAML document")
	} else if err != io.EOF {
		return Config{}, fmt.Errorf("%w: %w", configError(path), err)
	}
	r := configReader{}
	var version int64
	r.fields("", root.Content[0], fields{"version": &version, "providers": &providers, "models": &models, "roles": &roles})
	if version != 1 {
		r.reject("version", "expected integer 1")
	}
	cfg := Config{
		Providers: make(map[string]ProviderConfig),
		Models:    make(map[string]Spec),
		Roles:     make(map[Role]map[Tier]string),
	}
	for name, node := range r.mapping("providers", &providers) {
		var p ProviderConfig
		r.fields(keyPath("providers", name), node, fields{
			"kind": &p.Kind, "base_url": &p.BaseURL, "api_key_env": &p.APIKeyEnv,
			"region": &p.Region, "profile": &p.Profile,
		})
		cfg.Providers[name] = p
	}
	for name, node := range r.mapping("models", &models) {
		var s Spec
		r.fields(keyPath("models", name), node, fields{"provider": &s.Provider, "name": &s.Name, "prices": fields{
			"input": &s.Prices.Input, "cache_write": &s.Prices.CacheWrite, "cached": &s.Prices.Cached, "output": &s.Prices.Output,
		}})
		cfg.Models[name] = s
	}
	for role, node := range r.mapping("roles", &roles) {
		path := keyPath("roles", role)
		tiers := make(map[Tier]string)
		for tier, node := range r.mapping(path, node) {
			var model string
			r.field(keyPath(path, tier), node, &model)
			tiers[Tier(tier)] = model
		}
		cfg.Roles[Role(role)] = tiers
	}
	if r.err != nil {
		return Config{}, r.err
	}
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

type fields map[string]any

type configReader struct{ err error }

func (r *configReader) reject(path, reason string) {
	if r.err == nil {
		r.err = configError(path + ": " + reason)
	}
}

func (r *configReader) mapping(path string, node *yaml.Node) map[string]*yaml.Node {
	if node.Kind != yaml.MappingNode || node.ShortTag() != "!!map" {
		r.reject(cmp.Or(path, "config"), "expected a mapping")
		return nil
	}
	out := make(map[string]*yaml.Node, len(node.Content)/2)
	for i := 0; i < len(node.Content); i += 2 {
		key := resolveAlias(node.Content[i])
		switch {
		case key.Kind != yaml.ScalarNode || key.ShortTag() != "!!str":
			r.reject(keyPath(path, key.Value), "expected a string key")
		case out[key.Value] != nil:
			r.reject(keyPath(path, key.Value), "duplicate key")
		default:
			out[key.Value] = resolveAlias(node.Content[i+1])
		}
	}
	return out
}

func resolveAlias(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.AliasNode {
		return node.Alias
	}
	return node
}

func (r *configReader) fields(path string, node *yaml.Node, allowed fields) {
	for key, child := range r.mapping(path, node) {
		r.field(keyPath(path, key), child, allowed[key])
	}
}

func (r *configReader) field(path string, node *yaml.Node, dst any) {
	switch v := dst.(type) {
	case *yaml.Node:
		*v = *node
	case fields:
		r.fields(path, node, v)
	case *string:
		if node.Kind != yaml.ScalarNode || node.ShortTag() != "!!str" {
			r.reject(path, "expected a string")
			return
		}
		*v = node.Value
	case *int64:
		if node.Kind != yaml.ScalarNode || node.ShortTag() != "!!int" || node.Decode(v) != nil {
			r.reject(path, "expected an integer")
		}
	default:
		r.reject(path, "unknown key")
	}
}

func keyPath(path, key string) string {
	key = cmp.Or(key, `""`)
	if path == "" {
		return key
	}
	return path + "." + key
}

func (cfg Config) validate() error {
	for key, spec := range cfg.Models {
		path := keyPath("models", key)
		if _, ok := cfg.Providers[spec.Provider]; !ok {
			return configError(path + ".provider: unknown provider")
		}
		p := spec.Prices
		for field, price := range map[string]int64{
			"input": p.Input, "cache_write": p.CacheWrite, "cached": p.Cached, "output": p.Output,
		} {
			if price < 0 || price > 1e12 {
				return configError(path + ".prices." + field + ": price outside [0, 10^12]")
			}
		}
	}
	for role, tiers := range cfg.Roles {
		path := keyPath("roles", string(role))
		if !validRole(role) {
			return configError(path + ": unknown role")
		}
		for tier, model := range tiers {
			if tier == "" {
				return configError(keyPath(path, string(tier)) + ": empty tier")
			}
			if _, ok := cfg.Models[model]; !ok {
				return configError(keyPath(path, string(tier)) + ": unknown model")
			}
		}
	}
	return nil
}

func configError(detail string) *Error { return &Error{Code: "config_invalid", Detail: detail} }

func validRole(role Role) bool {
	switch role {
	case "router", "architect", "lead", "test_author", "implementer", "integrator", "reviewer":
		return true
	default:
		return false
	}
}
