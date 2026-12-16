package model

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

const gatewaySetupExampleYAML = `version: 1
providers:
  local: {kind: openai, base_url: "http://localhost:11434/v1", api_key_env: ""}
models:
  coder: {provider: local, name: qwen2.5-coder, prices: {input: 0, cache_write: 0, cached: 0, output: 0}}
roles:
  implementer: {local: coder}
`

const gatewaySetupMissingModelYAML = `version: 1
providers: {}
models: {}
roles: {implementer: {local: missing}}
`

func guardGatewaySetup(t *testing.T) {
	if r := recover(); r != nil {
		t.Fatalf("panic: %v", r)
	}
}

func writeGatewaySetupYAML(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "models.yaml")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func requireGatewaySetupConfigError(t *testing.T, err error, path string) {
	t.Helper()
	var gatewayError *Error
	if !errors.As(err, &gatewayError) || gatewayError == nil || gatewayError.Code != "config_invalid" {
		t.Fatalf("error = %T %v, want *Error with code config_invalid", err, err)
	}
	if path != "" && !strings.Contains(gatewayError.Detail, path) {
		t.Errorf("config_invalid detail = %q, want path %q", gatewayError.Detail, path)
	}
}

func gatewaySetupExampleConfig() Config {
	return Config{
		Providers: map[string]ProviderConfig{
			"local": {Kind: "openai", BaseURL: "http://localhost:11434/v1"},
		},
		Models: map[string]Spec{
			"coder": {Provider: "local", Name: "qwen2.5-coder"},
		},
		Roles: map[Role]map[Tier]string{"implementer": {"local": "coder"}},
	}
}

func TestAC1_GatewaySetupLoadTypedConfig(t *testing.T) {
	defer guardGatewaySetup(t)

	t.Run("contract_example", func(t *testing.T) {
		defer guardGatewaySetup(t)
		got, err := LoadConfig(writeGatewaySetupYAML(t, gatewaySetupExampleYAML))
		if want := gatewaySetupExampleConfig(); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("LoadConfig = %#v, %v; want %#v", got, err, want)
		}
	})

	t.Run("provider_fields_and_integer_prices", func(t *testing.T) {
		defer guardGatewaySetup(t)
		data := `version: 1
providers:
  local: {kind: openai, base_url: "http://localhost:11434/v1", api_key_env: TEST_GATEWAY_API_KEY}
  hosted: {kind: bedrock, region: us-east-1, profile: test-gateway}
models:
  coder: {provider: local, name: qwen2.5-coder, prices: {input: 3000000, cache_write: 4000000, cached: 500000, output: 1000000000000}}
  public: {provider: hosted, name: test-model, prices: {input: 1, cache_write: 2, cached: 3, output: 4}}
roles:
  implementer: {local: coder}
  reviewer: {local: coder, remote: public}
`
		want := Config{
			Providers: map[string]ProviderConfig{
				"local":  {Kind: "openai", BaseURL: "http://localhost:11434/v1", APIKeyEnv: "TEST_GATEWAY_API_KEY"},
				"hosted": {Kind: "bedrock", Region: "us-east-1", Profile: "test-gateway"},
			},
			Models: map[string]Spec{
				"coder":  {Provider: "local", Name: "qwen2.5-coder", Prices: Prices{Input: 3_000_000, CacheWrite: 4_000_000, Cached: 500_000, Output: 1_000_000_000_000}},
				"public": {Provider: "hosted", Name: "test-model", Prices: Prices{Input: 1, CacheWrite: 2, Cached: 3, Output: 4}},
			},
			Roles: map[Role]map[Tier]string{
				"implementer": {"local": "coder"},
				"reviewer":    {"local": "coder", "remote": "public"},
			},
		}
		got, err := LoadConfig(writeGatewaySetupYAML(t, data))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("LoadConfig = %#v, %v; want %#v", got, err, want)
		}
	})
}

func TestAC1_GatewaySetupRejectInvalidYAML(t *testing.T) {
	defer guardGatewaySetup(t)

	t.Run("contract_example_missing_model", func(t *testing.T) {
		defer guardGatewaySetup(t)
		_, err := LoadConfig(writeGatewaySetupYAML(t, gatewaySetupMissingModelYAML))
		requireGatewaySetupConfigError(t, err, "roles.implementer.local")
	})

	for _, tc := range []struct{ name, from, to, path string }{
		{"wrong_version", "version: 1", "version: 2", "version"},
		{"string_version", "version: 1", `version: "1"`, "version"},
		{"unknown_top_level_key", "version: 1", "version: 1\nextra: true", "extra"},
		{"unknown_provider_key", "kind: openai", "kind: openai, extra: true", "providers.local.extra"},
		{"unknown_model_key", "provider: local", "provider: local, extra: true", "models.coder.extra"},
		{"unknown_price_key", "input: 0", "input: 0, extra: 0", "models.coder.prices.extra"},
		{"missing_provider", "provider: local", "provider: missing", "models.coder.provider"},
		{"unknown_role", "implementer:", "unknown:", "roles.unknown"},
		{"empty_tier", "local: coder", `"": coder`, "roles.implementer"},
		{"non_integer_price", "input: 0", "input: 1.5", "models.coder.prices.input"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guardGatewaySetup(t)
			data := strings.Replace(gatewaySetupExampleYAML, tc.from, tc.to, 1)
			_, err := LoadConfig(writeGatewaySetupYAML(t, data))
			requireGatewaySetupConfigError(t, err, tc.path)
		})
	}

	for _, field := range []string{"input", "cache_write", "cached", "output"} {
		for _, price := range []struct{ name, value string }{{"negative", "-1"}, {"above_limit", "1000000000001"}} {
			t.Run(field+"_"+price.name, func(t *testing.T) {
				defer guardGatewaySetup(t)
				data := strings.Replace(gatewaySetupExampleYAML, field+": 0", field+": "+price.value, 1)
				_, err := LoadConfig(writeGatewaySetupYAML(t, data))
				requireGatewaySetupConfigError(t, err, "models.coder.prices."+field)
			})
		}
	}
}

func TestAC1_GatewaySetupShippedLocalDefault(t *testing.T) {
	defer guardGatewaySetup(t)
	path := filepath.Join("..", "..", "config", "models.yaml")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig(%s): %v", path, err)
	}
	if len(cfg.Providers) != 1 || len(cfg.Models) != 1 {
		t.Fatalf("default config has %d providers and %d models, want one local provider and one local model", len(cfg.Providers), len(cfg.Models))
	}
	for _, role := range []Role{"router", "architect", "lead", "test_author", "implementer", "integrator", "reviewer"} {
		model, ok := cfg.Models[cfg.Roles[role]["local"]]
		if !ok || model.Name == "" || model.Prices != (Prices{}) {
			t.Errorf("role %q local entry = %+v, want configured zero-price model", role, model)
			continue
		}
		provider, ok := cfg.Providers[model.Provider]
		if !ok || provider.Kind != "openai" || provider.BaseURL != "http://localhost:11434/v1" || provider.APIKeyEnv != "" {
			t.Errorf("role %q local provider = %+v, want keyless OpenAI-compatible Ollama endpoint", role, provider)
		}
	}
}

type gatewaySetupProvider struct {
	health func(context.Context) error
}

func (gatewaySetupProvider) Complete(context.Context, string, Request) (Reply, error) {
	panic("gateway setup must not call Provider.Complete")
}

func (p gatewaySetupProvider) Health(ctx context.Context) error {
	if p.health == nil {
		return nil
	}
	return p.health(ctx)
}

func forbiddenGatewaySetupFactory(t *testing.T) Factory {
	return func(name string, _ ProviderConfig) (Provider, error) {
		t.Errorf("unexpected factory call for %q", name)
		return nil, errors.New("factory must be skipped")
	}
}

func TestAC2_GatewaySetupNewModes(t *testing.T) {
	defer guardGatewaySetup(t)
	cfg := gatewaySetupExampleConfig()
	for _, tc := range []struct {
		name             string
		options          Options
		forbiddenFactory bool
		invalid          bool
	}{
		{name: "live_requires_factory", invalid: true},
		{name: "record_requires_factory", options: Options{RecordDir: t.TempDir()}, invalid: true},
		{name: "replay_without_factory", options: Options{ReplayDir: t.TempDir()}},
		{name: "replay_skips_factory", options: Options{ReplayDir: t.TempDir()}, forbiddenFactory: true},
		{name: "record_and_replay_conflict", options: Options{RecordDir: t.TempDir(), ReplayDir: t.TempDir()}, forbiddenFactory: true, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guardGatewaySetup(t)
			var factories map[string]Factory
			if tc.forbiddenFactory {
				factories = map[string]Factory{"openai": forbiddenGatewaySetupFactory(t)}
			}
			gateway, err := New(cfg, factories, tc.options)
			if tc.invalid {
				requireGatewaySetupConfigError(t, err, "")
				return
			}
			if err != nil || gateway == nil {
				t.Fatalf("New returned gateway present = %t, error = %v; want a replay gateway", gateway != nil, err)
			}
		})
	}
}

func TestAC2_GatewaySetupNewValidatesDirectConfig(t *testing.T) {
	defer guardGatewaySetup(t)
	for _, tc := range []struct {
		name   string
		mutate func(Config)
	}{
		{"missing_provider", func(c Config) { delete(c.Providers, "local") }},
		{"missing_model", func(c Config) { delete(c.Models, "coder") }},
		{"invalid_role", func(c Config) { c.Roles["unknown"] = map[Tier]string{"local": "coder"} }},
		{"empty_tier", func(c Config) { c.Roles["implementer"][""] = "coder" }},
		{"invalid_price", func(c Config) {
			model := c.Models["coder"]
			model.Prices.Output = -1
			c.Models["coder"] = model
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guardGatewaySetup(t)
			cfg := gatewaySetupExampleConfig()
			tc.mutate(cfg)
			_, err := New(cfg, nil, Options{ReplayDir: t.TempDir()})
			requireGatewaySetupConfigError(t, err, "")
		})
	}

	t.Run("unused_provider_kind_still_requires_factory", func(t *testing.T) {
		defer guardGatewaySetup(t)
		cfg := gatewaySetupExampleConfig()
		cfg.Providers["unused"] = ProviderConfig{Kind: "bedrock", Region: "us-east-1"}
		factories := map[string]Factory{"openai": func(string, ProviderConfig) (Provider, error) {
			return gatewaySetupProvider{}, nil
		}}
		_, err := New(cfg, factories, Options{})
		requireGatewaySetupConfigError(t, err, "")
	})
}

func TestAC2_GatewaySetupNewFromEnv(t *testing.T) {
	defer guardGatewaySetup(t)
	for _, tc := range []struct {
		name, yaml, errorPath string
		record, replay        bool
		factory, wantCall     bool
		invalid               bool
	}{
		{name: "live", factory: true, wantCall: true},
		{name: "record", record: true, factory: true, wantCall: true},
		{name: "replay_without_factory", replay: true},
		{name: "replay_skips_factory", replay: true, factory: true},
		{name: "record_and_replay_conflict", record: true, replay: true, factory: true, invalid: true},
		{name: "invalid_yaml_in_replay", yaml: gatewaySetupMissingModelYAML, errorPath: "roles.implementer.local", replay: true, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guardGatewaySetup(t)
			t.Setenv("PURSER_MODEL_RECORD", "")
			t.Setenv("PURSER_MODEL_REPLAY", "")
			if tc.record {
				t.Setenv("PURSER_MODEL_RECORD", t.TempDir())
			}
			if tc.replay {
				t.Setenv("PURSER_MODEL_REPLAY", t.TempDir())
			}
			data := tc.yaml
			if data == "" {
				data = gatewaySetupExampleYAML
			}
			var calls atomic.Int32
			var factories map[string]Factory
			if tc.factory {
				build := forbiddenGatewaySetupFactory(t)
				if tc.wantCall {
					build = func(name string, provider ProviderConfig) (Provider, error) {
						calls.Add(1)
						if want := gatewaySetupExampleConfig().Providers["local"]; name != "local" || provider != want {
							t.Errorf("factory got %q, %+v; want local, %+v", name, provider, want)
						}
						return gatewaySetupProvider{}, nil
					}
				}
				factories = map[string]Factory{"openai": build}
			}
			gateway, err := NewFromEnv(writeGatewaySetupYAML(t, data), factories)
			if tc.invalid {
				requireGatewaySetupConfigError(t, err, tc.errorPath)
				return
			}
			if err != nil || gateway == nil {
				t.Fatalf("NewFromEnv returned gateway present = %t, error = %v", gateway != nil, err)
			}
			if tc.wantCall && calls.Load() != 1 {
				t.Errorf("factory calls = %d, want 1", calls.Load())
			}
		})
	}
}

func TestAC3_GatewaySetupModelsInventoryAndHealth(t *testing.T) {
	defer guardGatewaySetup(t)
	cfg := Config{
		Providers: map[string]ProviderConfig{
			"primary":   {Kind: "fake"},
			"secondary": {Kind: "fake"},
		},
		Models: map[string]Spec{
			"model-a": {Provider: "primary", Name: "primary-a"},
			"model-b": {Provider: "secondary", Name: "secondary-b"},
			"model-c": {Provider: "primary", Name: "primary-c"},
		},
		Roles: map[Role]map[Tier]string{
			"reviewer":    {"fast": "model-b"},
			"implementer": {"slow": "model-a", "fast": "model-b"},
			"architect":   {"slow": "model-c", "fast": "model-a"},
		},
	}
	want := []Info{
		{Role: "architect", Tier: "fast", Provider: "primary", Model: "primary-a", Healthy: true},
		{Role: "architect", Tier: "slow", Provider: "primary", Model: "primary-c", Healthy: true},
		{Role: "implementer", Tier: "fast", Provider: "secondary", Model: "secondary-b", Healthy: false},
		{Role: "implementer", Tier: "slow", Provider: "primary", Model: "primary-a", Healthy: true},
		{Role: "reviewer", Tier: "fast", Provider: "secondary", Model: "secondary-b", Healthy: false},
	}

	t.Run("live_checks_each_provider_again_on_every_list", func(t *testing.T) {
		defer guardGatewaySetup(t)
		var primaryCalls, secondaryCalls atomic.Int32
		unhealthy := errors.New("health check failed")
		providers := map[string]Provider{
			"primary": gatewaySetupProvider{health: func(context.Context) error {
				if primaryCalls.Add(1) == 1 {
					return nil
				}
				return unhealthy
			}},
			"secondary": gatewaySetupProvider{health: func(context.Context) error {
				if secondaryCalls.Add(1) == 1 {
					return unhealthy
				}
				return nil
			}},
		}
		gateway, err := New(cfg, map[string]Factory{"fake": func(name string, _ ProviderConfig) (Provider, error) {
			return providers[name], nil
		}}, Options{})
		if err != nil || gateway == nil {
			t.Fatalf("New returned gateway present = %t, error = %v", gateway != nil, err)
		}

		expected := slices.Clone(want)
		for n := int32(1); n <= 2; n++ {
			if got := gateway.Models(t.Context()); !slices.Equal(got, expected) {
				t.Errorf("Models call %d = %+v, want %+v", n, got, expected)
			}
			if primary, secondary := primaryCalls.Load(), secondaryCalls.Load(); primary != n || secondary != n {
				t.Errorf("after Models call %d, health calls = primary %d, secondary %d; want %d each", n, primary, secondary, n)
			}
			for i := range expected {
				expected[i].Healthy = !expected[i].Healthy
			}
		}
	})

	t.Run("replay_lists_all_entries_as_healthy", func(t *testing.T) {
		defer guardGatewaySetup(t)
		factories := map[string]Factory{"fake": forbiddenGatewaySetupFactory(t)}
		gateway, err := New(cfg, factories, Options{ReplayDir: t.TempDir()})
		if err != nil || gateway == nil {
			t.Fatalf("New replay returned gateway present = %t, error = %v", gateway != nil, err)
		}
		expected := slices.Clone(want)
		for i := range expected {
			expected[i].Healthy = true
		}
		if got := gateway.Models(t.Context()); !slices.Equal(got, expected) {
			t.Errorf("Models in replay = %+v, want %+v", got, expected)
		}
	})
}
