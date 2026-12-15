package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAC1_RoleTierResolution(t *testing.T) {
	defer guard(t)

	localProv := &fakeProvider{
		steps: []scriptedStep{
			{reply: Reply{Text: "local reply", InputTokens: 10, OutputTokens: 5}},
		},
	}
	cloudProv := &fakeProvider{
		steps: []scriptedStep{
			{reply: Reply{Text: "cloud reply", InputTokens: 20, OutputTokens: 8}},
		},
	}

	cfg := Config{
		Providers: map[string]ProviderConfig{
			"ollama":  {Kind: "openai", BaseURL: "http://localhost:11434/v1"},
			"bedrock": {Kind: "bedrock", Region: "us-east-1"},
		},
		Models: map[string]Spec{
			"local_qwen": {Provider: "ollama", Name: "qwen2.5-coder:14b"},
			"sonnet_4":   {Provider: "bedrock", Name: "anthropic.claude-sonnet-4"},
		},
		Roles: map[Role]map[Tier]string{
			"implementer": {"local": "local_qwen"},
			"architect":   {"sonnet": "sonnet_4"},
		},
	}

	factories := map[string]Factory{
		"openai": func(name string, p ProviderConfig) (Provider, error) {
			if name != "ollama" || p.BaseURL != "http://localhost:11434/v1" {
				t.Errorf("unexpected openai factory args: name=%q cfg=%+v", name, p)
			}
			return localProv, nil
		},
		"bedrock": func(name string, p ProviderConfig) (Provider, error) {
			if name != "bedrock" || p.Region != "us-east-1" {
				t.Errorf("unexpected bedrock factory args: name=%q cfg=%+v", name, p)
			}
			return cloudProv, nil
		},
	}

	gw, err := New(cfg, factories, Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	t.Run("mapped_implementer_local", func(t *testing.T) {
		defer guard(t)
		req := simpleRequest()
		resp, err := gw.Complete(context.Background(), req)
		if err != nil {
			t.Fatalf("Complete: %v", err)
		}
		if resp.Text != "local reply" {
			t.Fatalf("got Text=%q, want %q", resp.Text, "local reply")
		}
		if resp.Usage.Provider != "ollama" || resp.Usage.Model != "qwen2.5-coder:14b" {
			t.Fatalf("got Usage provider/model = %q/%q, want ollama/qwen2.5-coder:14b", resp.Usage.Provider, resp.Usage.Model)
		}
		if localProv.callCount() != 1 || localProv.callAt(0).model != "qwen2.5-coder:14b" {
			t.Fatalf("expected 1 call to local provider with model qwen2.5-coder:14b, got %d calls", localProv.callCount())
		}
	})

	t.Run("mapped_architect_sonnet", func(t *testing.T) {
		defer guard(t)
		req := Request{
			Role:        "architect",
			Tier:        "sonnet",
			Messages:    []Message{{Role: "user", Content: "design"}},
			MaxTokens:   128,
			Temperature: 0,
		}
		resp, err := gw.Complete(context.Background(), req)
		if err != nil {
			t.Fatalf("Complete: %v", err)
		}
		if resp.Text != "cloud reply" {
			t.Fatalf("got Text=%q, want %q", resp.Text, "cloud reply")
		}
		if resp.Usage.Provider != "bedrock" || resp.Usage.Model != "anthropic.claude-sonnet-4" {
			t.Fatalf("got Usage provider/model = %q/%q, want bedrock/anthropic.claude-sonnet-4", resp.Usage.Provider, resp.Usage.Model)
		}
	})

	t.Run("unmapped_tier_is_no_model", func(t *testing.T) {
		defer guard(t)
		beforeLocal := localProv.callCount()
		beforeCloud := cloudProv.callCount()
		req := Request{
			Role:        "implementer",
			Tier:        "opus",
			Messages:    []Message{{Role: "user", Content: "hi"}},
			MaxTokens:   64,
			Temperature: 0,
		}
		_, err := gw.Complete(context.Background(), req)
		assertErrorCode(t, err, "no_model")
		if localProv.callCount() != beforeLocal || cloudProv.callCount() != beforeCloud {
			t.Fatalf("expected 0 provider calls on no_model")
		}
	})

	t.Run("unmapped_role_is_no_model", func(t *testing.T) {
		defer guard(t)
		beforeLocal := localProv.callCount()
		beforeCloud := cloudProv.callCount()
		req := Request{
			Role:        "reviewer",
			Tier:        "local",
			Messages:    []Message{{Role: "user", Content: "review"}},
			MaxTokens:   64,
			Temperature: 0,
		}
		_, err := gw.Complete(context.Background(), req)
		assertErrorCode(t, err, "no_model")
		if localProv.callCount() != beforeLocal || cloudProv.callCount() != beforeCloud {
			t.Fatalf("expected 0 provider calls on no_model")
		}
	})
}

func TestAC1_LoadConfigValidAndDefault(t *testing.T) {
	defer guard(t)

	t.Run("contract_valid_example", func(t *testing.T) {
		defer guard(t)
		path := writeTempYAML(t, `version: 1
providers:
  local: {kind: openai, base_url: "http://localhost:11434/v1", api_key_env: ""}
models:
  coder: {provider: local, name: qwen2.5-coder, prices: {input: 0, cache_write: 0, cached: 0, output: 0}}
roles:
  implementer: {local: coder}
`)
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		want := Config{
			Providers: map[string]ProviderConfig{
				"local": {Kind: "openai", BaseURL: "http://localhost:11434/v1", APIKeyEnv: ""},
			},
			Models: map[string]Spec{
				"coder": {Provider: "local", Name: "qwen2.5-coder", Prices: Prices{}},
			},
			Roles: map[Role]map[Tier]string{
				"implementer": {"local": "coder"},
			},
		}
		if !reflect.DeepEqual(cfg, want) {
			t.Fatalf("LoadConfig contract example mismatch:\ngot:  %+v\nwant: %+v", cfg, want)
		}
	})

	t.Run("valid_full_yaml", func(t *testing.T) {
		defer guard(t)
		path := writeTempYAML(t, `version: 1
providers:
  ollama:
    kind: openai
    base_url: http://localhost:11434/v1
    api_key_env: ""
  aws:
    kind: bedrock
    region: us-east-1
    profile: dev
models:
  local_model:
    provider: ollama
    name: qwen2.5-coder:14b
    prices:
      input: 0
      cache_write: 0
      cached: 0
      output: 0
  paid_model:
    provider: aws
    name: anthropic.claude-sonnet
    prices:
      input: 3000000
      cache_write: 3750000
      cached: 300000
      output: 1000000000000
roles:
  router:
    local: local_model
  architect:
    sonnet: paid_model
  lead:
    local: local_model
  test_author:
    local: local_model
  implementer:
    local: local_model
    sonnet: paid_model
  integrator:
    local: local_model
  reviewer:
    sonnet: paid_model
`)
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		want := Config{
			Providers: map[string]ProviderConfig{
				"ollama": {Kind: "openai", BaseURL: "http://localhost:11434/v1", APIKeyEnv: ""},
				"aws":    {Kind: "bedrock", Region: "us-east-1", Profile: "dev"},
			},
			Models: map[string]Spec{
				"local_model": {
					Provider: "ollama",
					Name:     "qwen2.5-coder:14b",
					Prices:   Prices{},
				},
				"paid_model": {
					Provider: "aws",
					Name:     "anthropic.claude-sonnet",
					Prices: Prices{
						Input:      3000000,
						CacheWrite: 3750000,
						Cached:     300000,
						Output:     1000000000000,
					},
				},
			},
			Roles: map[Role]map[Tier]string{
				"router":      {"local": "local_model"},
				"architect":   {"sonnet": "paid_model"},
				"lead":        {"local": "local_model"},
				"test_author": {"local": "local_model"},
				"implementer": {"local": "local_model", "sonnet": "paid_model"},
				"integrator":  {"local": "local_model"},
				"reviewer":    {"sonnet": "paid_model"},
			},
		}
		if !reflect.DeepEqual(cfg, want) {
			t.Fatalf("LoadConfig mismatch:\ngot:  %+v\nwant: %+v", cfg, want)
		}
	})

	t.Run("shipped_default_config_models_yaml", func(t *testing.T) {
		defer guard(t)
		cfgPath := filepath.Join("..", "..", "config", "models.yaml")
		cfg, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatalf("LoadConfig(%s): %v", cfgPath, err)
		}
		if len(cfg.Providers) != 1 {
			t.Fatalf("expected exactly 1 active provider in config/models.yaml, got %d (%+v)", len(cfg.Providers), cfg.Providers)
		}
		var provKey string
		var provCfg ProviderConfig
		for k, v := range cfg.Providers {
			provKey, provCfg = k, v
		}
		if provCfg.Kind != "openai" || provCfg.BaseURL != "http://localhost:11434/v1" || provCfg.APIKeyEnv != "" {
			t.Fatalf("unexpected default provider %q: %+v", provKey, provCfg)
		}
		if len(cfg.Models) != 1 {
			t.Fatalf("expected exactly 1 active model in config/models.yaml, got %d (%+v)", len(cfg.Models), cfg.Models)
		}
		var modelKey string
		var modelSpec Spec
		for k, v := range cfg.Models {
			modelKey, modelSpec = k, v
		}
		if modelSpec.Provider != provKey || modelSpec.Name == "" || modelSpec.Prices != (Prices{}) {
			t.Fatalf("unexpected default model %q: %+v", modelKey, modelSpec)
		}
		for _, role := range allRoles {
			tiers, ok := cfg.Roles[role]
			if !ok {
				t.Fatalf("default config/models.yaml missing role %q", role)
			}
			if tiers["local"] != modelKey {
				t.Fatalf("default config/models.yaml role %q local tier = %q, want %q", role, tiers["local"], modelKey)
			}
		}
	})
}

func TestAC1_LoadConfigInvalid(t *testing.T) {
	defer guard(t)

	cases := []struct {
		name     string
		yaml     string
		wantPath string
	}{
		{
			name: "wrong_version",
			yaml: `version: 2
providers:
  ollama: {kind: openai, base_url: "http://localhost:11434/v1"}
models:
  m1: {provider: ollama, name: qwen}
roles:
  implementer: {local: m1}
`,
			wantPath: "version",
		},
		{
			name: "missing_version",
			yaml: `providers:
  ollama: {kind: openai, base_url: "http://localhost:11434/v1"}
models:
  m1: {provider: ollama, name: qwen}
roles:
  implementer: {local: m1}
`,
			wantPath: "version",
		},
		{
			name: "missing_providers",
			yaml: `version: 1
models: {}
roles: {}
`,
			wantPath: "providers",
		},
		{
			name: "missing_models",
			yaml: `version: 1
providers: {}
roles: {}
`,
			wantPath: "models",
		},
		{
			name: "missing_roles",
			yaml: `version: 1
providers: {}
models: {}
`,
			wantPath: "roles",
		},
		{
			name: "unknown_top_level_key",
			yaml: `version: 1
providers: {}
models: {}
roles: {}
extra: true
`,
			wantPath: "extra",
		},
		{
			name: "unknown_provider_key",
			yaml: `version: 1
providers:
  ollama:
    kind: openai
    bogus: 1
models: {}
roles: {}
`,
			wantPath: "providers.ollama.bogus",
		},
		{
			name: "unknown_model_key",
			yaml: `version: 1
providers:
  ollama: {kind: openai}
models:
  m1:
    provider: ollama
    name: qwen
    bogus: 1
roles: {}
`,
			wantPath: "models.m1.bogus",
		},
		{
			name: "unknown_price_key",
			yaml: `version: 1
providers:
  ollama: {kind: openai}
models:
  m1:
    provider: ollama
    name: qwen
    prices:
      input: 0
      bogus: 1
roles: {}
`,
			wantPath: "models.m1.prices.bogus",
		},
		{
			name: "model_missing_provider",
			yaml: `version: 1
providers:
  ollama: {kind: openai}
models:
  m1:
    provider: ghost
    name: qwen
roles: {}
`,
			wantPath: "models.m1.provider",
		},
		{
			name: "unknown_role",
			yaml: `version: 1
providers:
  ollama: {kind: openai}
models:
  m1: {provider: ollama, name: qwen}
roles:
  hacker: {local: m1}
`,
			wantPath: "roles.hacker",
		},
		{
			name: "empty_tier_name",
			yaml: `version: 1
providers:
  ollama: {kind: openai}
models:
  m1: {provider: ollama, name: qwen}
roles:
  implementer:
    "": m1
`,
			wantPath: "roles.implementer",
		},
		{
			name:     "contract_example_role_missing_model",
			yaml:     "version: 1\nproviders: {}\nmodels: {}\nroles: {implementer: {local: missing}}\n",
			wantPath: "roles.implementer.local",
		},
		{
			name: "negative_input_price",
			yaml: `version: 1
providers:
  ollama: {kind: openai}
models:
  m1:
    provider: ollama
    name: qwen
    prices:
      input: -1
roles: {}
`,
			wantPath: "models.m1.prices.input",
		},
		{
			name: "negative_cache_write_price",
			yaml: `version: 1
providers:
  ollama: {kind: openai}
models:
  m1:
    provider: ollama
    name: qwen
    prices:
      cache_write: -5
roles: {}
`,
			wantPath: "models.m1.prices.cache_write",
		},
		{
			name: "negative_cached_price",
			yaml: `version: 1
providers:
  ollama: {kind: openai}
models:
  m1:
    provider: ollama
    name: qwen
    prices:
      cached: -1
roles: {}
`,
			wantPath: "models.m1.prices.cached",
		},
		{
			name: "negative_output_price",
			yaml: `version: 1
providers:
  ollama: {kind: openai}
models:
  m1:
    provider: ollama
    name: qwen
    prices:
      output: -10
roles: {}
`,
			wantPath: "models.m1.prices.output",
		},
		{
			name: "price_above_1e12",
			yaml: `version: 1
providers:
  ollama: {kind: openai}
models:
  m1:
    provider: ollama
    name: qwen
    prices:
      output: 1000000000001
roles: {}
`,
			wantPath: "models.m1.prices.output",
		},
		{
			name: "non_integer_price",
			yaml: `version: 1
providers:
  ollama: {kind: openai}
models:
  m1:
    provider: ollama
    name: qwen
    prices:
      input: 3.5
roles: {}
`,
			wantPath: "models.m1.prices.input",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			path := writeTempYAML(t, tc.yaml)
			_, err := LoadConfig(path)
			me := requireErrorCode(t, err, "config_invalid")
			if !strings.Contains(me.Detail, tc.wantPath) {
				t.Fatalf("got Detail=%q, want it to contain key path %q", me.Detail, tc.wantPath)
			}
		})
	}
}

func TestAC1_NewValidationAndModels(t *testing.T) {
	defer guard(t)

	t.Run("both_record_and_replay_is_config_invalid", func(t *testing.T) {
		defer guard(t)
		cfg := singleModelConfig(Prices{})
		_, err := New(cfg, map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) {
				t.Fatal("factory must not be called when options are invalid")
				return nil, nil
			},
		}, Options{
			RecordDir: t.TempDir(),
			ReplayDir: t.TempDir(),
		})
		assertErrorCode(t, err, "config_invalid")
	})

	t.Run("missing_factory_outside_replay_is_config_invalid", func(t *testing.T) {
		defer guard(t)
		cfg := singleModelConfig(Prices{})
		_, err := New(cfg, map[string]Factory{}, Options{})
		assertErrorCode(t, err, "config_invalid")
	})

	t.Run("new_from_env_both_vars_is_config_invalid", func(t *testing.T) {
		defer guard(t)
		yamlPath := writeTempYAML(t, `version: 1
providers:
  ollama: {kind: openai, base_url: "http://localhost:11434/v1"}
models:
  m1: {provider: ollama, name: qwen}
roles:
  implementer: {local: m1}
`)
		t.Setenv("PURSER_MODEL_RECORD", t.TempDir())
		t.Setenv("PURSER_MODEL_REPLAY", t.TempDir())
		_, err := NewFromEnv(yamlPath, nil)
		assertErrorCode(t, err, "config_invalid")
	})

	t.Run("models_sorted_and_health_checked_once_per_provider", func(t *testing.T) {
		defer guard(t)
		pHealthy := &fakeProvider{healthErr: nil}
		pDown := &fakeProvider{healthErr: errors.New("connection refused")}

		cfg := Config{
			Providers: map[string]ProviderConfig{
				"p_ok":   {Kind: "ok"},
				"p_down": {Kind: "down"},
			},
			Models: map[string]Spec{
				"m_local":  {Provider: "p_ok", Name: "qwen-14b"},
				"m_sonnet": {Provider: "p_down", Name: "claude-sonnet"},
				"m_opus":   {Provider: "p_down", Name: "claude-opus"},
			},
			Roles: map[Role]map[Tier]string{
				"router":      {"local": "m_local"},
				"implementer": {"sonnet": "m_sonnet", "local": "m_local"},
				"architect":   {"opus": "m_opus", "sonnet": "m_sonnet"},
			},
		}
		gw, err := New(cfg, map[string]Factory{
			"ok":   func(_ string, _ ProviderConfig) (Provider, error) { return pHealthy, nil },
			"down": func(_ string, _ ProviderConfig) (Provider, error) { return pDown, nil },
		}, Options{})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		got := gw.Models(context.Background())
		want := []Info{
			{Role: "architect", Tier: "opus", Provider: "p_down", Model: "claude-opus", Healthy: false},
			{Role: "architect", Tier: "sonnet", Provider: "p_down", Model: "claude-sonnet", Healthy: false},
			{Role: "implementer", Tier: "local", Provider: "p_ok", Model: "qwen-14b", Healthy: true},
			{Role: "implementer", Tier: "sonnet", Provider: "p_down", Model: "claude-sonnet", Healthy: false},
			{Role: "router", Tier: "local", Provider: "p_ok", Model: "qwen-14b", Healthy: true},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Models mismatch:\ngot:  %+v\nwant: %+v", got, want)
		}
		if pHealthy.healthCount() != 1 || pDown.healthCount() != 1 {
			t.Fatalf("expected Health called once per provider, got ok=%d down=%d", pHealthy.healthCount(), pDown.healthCount())
		}
	})
}

func TestAC2_ReplayMode(t *testing.T) {
	defer guard(t)

	cfg := Config{
		Providers: map[string]ProviderConfig{
			"ollama": {Kind: "openai", BaseURL: "http://127.0.0.1:1/unreachable"},
		},
		Models: map[string]Spec{
			"local_qwen": {
				Provider: "ollama",
				Name:     "qwen2.5-coder:14b",
				Prices:   Prices{Input: 3000000, CacheWrite: 3750000, Cached: 300000, Output: 15000000},
			},
		},
		Roles: map[Role]map[Tier]string{
			"implementer": {"local": "local_qwen"},
			"reviewer":    {"haiku": "local_qwen"},
		},
	}

	replayDir := filepath.Join("testdata", "replay")

	t.Run("no_factory_required_or_called", func(t *testing.T) {
		defer guard(t)
		// Nil factories map must succeed in replay mode.
		if _, err := New(cfg, nil, Options{ReplayDir: replayDir}); err != nil {
			t.Fatalf("New with nil factories in replay mode: %v", err)
		}

		// Provided factory must never be called in replay mode.
		poison := map[string]Factory{
			"openai": func(_ string, _ ProviderConfig) (Provider, error) {
				t.Fatal("provider factory must never be called in replay mode")
				return nil, nil
			},
		}
		gw, err := New(cfg, poison, Options{ReplayDir: replayDir})
		if err != nil {
			t.Fatalf("New with poison factory in replay mode: %v", err)
		}

		// Models in replay mode reports all healthy without calling any provider.
		models := gw.Models(context.Background())
		wantModels := []Info{
			{Role: "implementer", Tier: "local", Provider: "ollama", Model: "qwen2.5-coder:14b", Healthy: true},
			{Role: "reviewer", Tier: "haiku", Provider: "ollama", Model: "qwen2.5-coder:14b", Healthy: true},
		}
		if !reflect.DeepEqual(models, wantModels) {
			t.Fatalf("Models in replay mode:\ngot:  %+v\nwant: %+v", models, wantModels)
		}

		// Plain text replay fixture.
		req := Request{
			Role:         "implementer",
			Tier:         "local",
			StablePrefix: "You are a concise assistant.",
			System:       "Answer plainly.",
			Messages:     []Message{{Role: "user", Content: "hi"}},
			MaxTokens:    64,
			Temperature:  0,
			WorkID:       "W-1",
		}
		resp, err := gw.Complete(context.Background(), req)
		if err != nil {
			t.Fatalf("Complete plain replay: %v", err)
		}
		if resp.Text != "hello from replay" {
			t.Fatalf("got Text=%q, want %q", resp.Text, "hello from replay")
		}
		if resp.JSON != nil {
			t.Fatalf("got non-nil JSON for text request: %+v", resp.JSON)
		}
		if resp.Usage.Provider != "ollama" || resp.Usage.Model != "qwen2.5-coder:14b" ||
			resp.Usage.InputTokens != 1000 || resp.Usage.CacheWriteTokens != 200 ||
			resp.Usage.CachedTokens != 500 || resp.Usage.OutputTokens != 100 ||
			resp.Usage.USDMicros != 5400 || resp.Usage.Calls != 1 {
			t.Fatalf("unexpected replay usage: %+v", resp.Usage)
		}

		// Same record answers a different Role, Tier, and WorkID mapped to the same provider/model.
		reqOtherRole := req
		reqOtherRole.Role = "reviewer"
		reqOtherRole.Tier = "haiku"
		reqOtherRole.WorkID = "W-other"
		resp2, err := gw.Complete(context.Background(), reqOtherRole)
		if err != nil {
			t.Fatalf("Complete replay with different role/tier/work_id: %v", err)
		}
		if resp2.Text != "hello from replay" || resp2.Usage.USDMicros != 5400 || resp2.Usage.Calls != 1 {
			t.Fatalf("unexpected second replay response: %+v", resp2)
		}

		// Structured JSON replay fixture (with pretty-printed schema testing compaction).
		schemaReq := Request{
			Role:        "implementer",
			Tier:        "local",
			System:      "Return JSON.",
			Messages:    []Message{{Role: "user", Content: "give answer"}},
			Schema:      []byte("{\n  \"type\": \"object\",\n  \"required\": [\"answer\"],\n  \"properties\": {\"answer\": {\"type\": \"string\"}}\n}"),
			MaxTokens:   128,
			Temperature: 0.5,
		}
		sResp, err := gw.Complete(context.Background(), schemaReq)
		if err != nil {
			t.Fatalf("Complete schema replay: %v", err)
		}
		if sResp.Text != `{"answer":"replayed"}` {
			t.Fatalf("got Text=%q, want %q", sResp.Text, `{"answer":"replayed"}`)
		}
		if sResp.JSON["answer"] != "replayed" {
			t.Fatalf("got JSON=%+v, want answer=replayed", sResp.JSON)
		}
		if sResp.Usage.InputTokens != 250 || sResp.Usage.CachedTokens != 50 || sResp.Usage.OutputTokens != 25 || sResp.Usage.Calls != 1 {
			t.Fatalf("unexpected schema replay usage: %+v", sResp.Usage)
		}
	})

	t.Run("missing_record_is_replay_missing", func(t *testing.T) {
		defer guard(t)
		gw, err := New(cfg, nil, Options{ReplayDir: replayDir})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		req := Request{
			Role:        "implementer",
			Tier:        "local",
			Messages:    []Message{{Role: "user", Content: "never recorded"}},
			MaxTokens:   64,
			Temperature: 0,
		}
		_, err = gw.Complete(context.Background(), req)
		assertErrorCode(t, err, "replay_missing")
	})

	t.Run("new_from_env_replay", func(t *testing.T) {
		defer guard(t)
		yamlPath := writeTempYAML(t, `version: 1
providers:
  ollama: {kind: openai, base_url: "http://127.0.0.1:1/unreachable"}
models:
  local_qwen:
    provider: ollama
    name: qwen2.5-coder:14b
    prices:
      input: 3000000
      cache_write: 3750000
      cached: 300000
      output: 15000000
roles:
  implementer: {local: local_qwen}
`)
		t.Setenv("PURSER_MODEL_RECORD", "")
		t.Setenv("PURSER_MODEL_REPLAY", replayDir)
		gw, err := NewFromEnv(yamlPath, nil)
		if err != nil {
			t.Fatalf("NewFromEnv replay: %v", err)
		}
		resp, err := gw.Complete(context.Background(), Request{
			Role:         "implementer",
			Tier:         "local",
			StablePrefix: "You are a concise assistant.",
			System:       "Answer plainly.",
			Messages:     []Message{{Role: "user", Content: "hi"}},
			MaxTokens:    64,
			Temperature:  0,
		})
		if err != nil {
			t.Fatalf("Complete via NewFromEnv replay: %v", err)
		}
		if resp.Text != "hello from replay" {
			t.Fatalf("got Text=%q, want %q", resp.Text, "hello from replay")
		}
	})
}

func TestAC3_ReplayKeyContract(t *testing.T) {
	defer guard(t)

	base := Request{
		Role:         "implementer",
		Tier:         "local",
		StablePrefix: "prefix",
		System:       "sys",
		Messages:     []Message{{Role: "user", Content: "hi"}},
		Schema:       nil,
		MaxTokens:    64,
		Temperature:  0,
		WorkID:       "W-1",
	}

	got := ReplayKey("ollama", "qwen2.5-coder:14b", base)
	want := expectedReplayKey(t, "ollama", "qwen2.5-coder:14b", base)
	if len(got) != 64 || got != strings.ToLower(got) {
		t.Fatalf("ReplayKey = %q, want 64 lowercase hex chars", got)
	}
	if got != want {
		t.Fatalf("ReplayKey mismatch:\ngot:  %s\nwant: %s", got, want)
	}

	// Role, Tier, and WorkID must not affect ReplayKey.
	otherMeta := base
	otherMeta.Role = "architect"
	otherMeta.Tier = "opus"
	otherMeta.WorkID = "W-999"
	if k := ReplayKey("ollama", "qwen2.5-coder:14b", otherMeta); k != got {
		t.Fatalf("ReplayKey changed when only Role/Tier/WorkID changed: %s vs %s", k, got)
	}

	// Schema formatting differences must produce the same ReplayKey after json.Compact.
	compactReq := base
	compactReq.Schema = []byte(`{"type":"object","required":["a"]}`)
	prettyReq := base
	prettyReq.Schema = []byte("{\n  \"type\": \"object\",\n  \"required\": [\n    \"a\"\n  ]\n}")
	kCompact := ReplayKey("ollama", "qwen2.5-coder:14b", compactReq)
	kPretty := ReplayKey("ollama", "qwen2.5-coder:14b", prettyReq)
	wantSchemaKey := expectedReplayKey(t, "ollama", "qwen2.5-coder:14b", compactReq)
	if kCompact != wantSchemaKey || kPretty != wantSchemaKey {
		t.Fatalf("Schema ReplayKey mismatch: compact=%s pretty=%s want=%s", kCompact, kPretty, wantSchemaKey)
	}

	// Changing any key field must change the ReplayKey.
	mutations := []struct {
		name     string
		provider string
		model    string
		req      Request
	}{
		{"provider", "other", "qwen2.5-coder:14b", base},
		{"model", "ollama", "other-model", base},
		{"stable_prefix", "ollama", "qwen2.5-coder:14b", func() Request { r := base; r.StablePrefix = "other"; return r }()},
		{"system", "ollama", "qwen2.5-coder:14b", func() Request { r := base; r.System = "other"; return r }()},
		{"messages", "ollama", "qwen2.5-coder:14b", func() Request { r := base; r.Messages = []Message{{Role: "user", Content: "bye"}}; return r }()},
		{"schema", "ollama", "qwen2.5-coder:14b", compactReq},
		{"max_tokens", "ollama", "qwen2.5-coder:14b", func() Request { r := base; r.MaxTokens = 65; return r }()},
		{"temperature", "ollama", "qwen2.5-coder:14b", func() Request { r := base; r.Temperature = 0.5; return r }()},
	}
	for _, m := range mutations {
		t.Run("varies_with_"+m.name, func(t *testing.T) {
			defer guard(t)
			mk := ReplayKey(m.provider, m.model, m.req)
			if mk == got {
				t.Fatalf("ReplayKey did not change when %s changed", m.name)
			}
			if wantMK := expectedReplayKey(t, m.provider, m.model, m.req); mk != wantMK {
				t.Fatalf("ReplayKey for %s = %s, want %s", m.name, mk, wantMK)
			}
		})
	}
}

func TestAC3_RecordAndReplayRoundTrip(t *testing.T) {
	defer guard(t)

	const secretVal = "sk-test-secret-never-record-999"
	t.Setenv("TEST_PURSER_API_KEY", secretVal)

	t.Run("plain_text_record_file_format_and_replay", func(t *testing.T) {
		defer guard(t)
		recordDir := t.TempDir()
		prices := Prices{Input: 2000000, CacheWrite: 2500000, Cached: 200000, Output: 10000000}
		cfg := singleModelConfig(prices)
		prov := &fakeProvider{
			steps: []scriptedStep{
				{reply: Reply{
					Text:             "recorded answer",
					InputTokens:      500,
					CacheWriteTokens: 100,
					CachedTokens:     250,
					OutputTokens:     50,
				}},
			},
		}

		recGW, err := New(cfg, map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
		}, Options{RecordDir: recordDir})
		if err != nil {
			t.Fatalf("New record gateway: %v", err)
		}

		req := Request{
			Role:         "implementer",
			Tier:         "local",
			StablePrefix: "stable",
			System:       "variable",
			Messages:     []Message{{Role: "user", Content: "ping"}},
			MaxTokens:    100,
			Temperature:  0.25,
			WorkID:       "W-rec",
		}
		recResp, err := recGW.Complete(context.Background(), req)
		if err != nil {
			t.Fatalf("Complete record: %v", err)
		}

		wantKey := ReplayKey("fakeprov", "fake-model-v1", req)
		entries, err := os.ReadDir(recordDir)
		if err != nil {
			t.Fatalf("ReadDir(%s): %v", recordDir, err)
		}
		if len(entries) != 1 || entries[0].Name() != wantKey+".json" {
			names := make([]string, len(entries))
			for i, e := range entries {
				names[i] = e.Name()
			}
			t.Fatalf("RecordDir files = %v, want [%s.json]", names, wantKey)
		}

		raw, err := os.ReadFile(filepath.Join(recordDir, wantKey+".json"))
		if err != nil {
			t.Fatalf("ReadFile record: %v", err)
		}
		if strings.Contains(string(raw), secretVal) {
			t.Fatalf("record file leaked API key value")
		}
		wantFile := refRecordFile{
			Key:      wantKey,
			Provider: "fakeprov",
			Model:    "fake-model-v1",
			Request:  refReplayKeyInput(t, "fakeprov", "fake-model-v1", req),
			Reply: refRecordReply{
				Text:             "recorded answer",
				InputTokens:      500,
				CacheWriteTokens: 100,
				CachedTokens:     250,
				OutputTokens:     50,
			},
		}
		assertRecordFileExact(t, raw, wantFile)

		// Replay must answer with the same Response and never call a factory.
		repGW, err := New(cfg, map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) {
				t.Fatal("factory must not be called in replay mode")
				return nil, nil
			},
		}, Options{ReplayDir: recordDir})
		if err != nil {
			t.Fatalf("New replay gateway: %v", err)
		}
		repResp, err := repGW.Complete(context.Background(), req)
		if err != nil {
			t.Fatalf("Complete replay: %v", err)
		}
		if repResp.Text != recResp.Text ||
			repResp.Usage.Provider != recResp.Usage.Provider ||
			repResp.Usage.Model != recResp.Usage.Model ||
			repResp.Usage.InputTokens != recResp.Usage.InputTokens ||
			repResp.Usage.CacheWriteTokens != recResp.Usage.CacheWriteTokens ||
			repResp.Usage.CachedTokens != recResp.Usage.CachedTokens ||
			repResp.Usage.OutputTokens != recResp.Usage.OutputTokens ||
			repResp.Usage.USDMicros != recResp.Usage.USDMicros ||
			repResp.Usage.Calls != recResp.Usage.Calls {
			t.Fatalf("replay response differs from recorded:\nrec: %+v\nrep: %+v", recResp, repResp)
		}
	})

	t.Run("record_via_new_from_env", func(t *testing.T) {
		defer guard(t)
		recordDir := t.TempDir()
		yamlPath := writeTempYAML(t, `version: 1
providers:
  fakeprov: {kind: fake, base_url: "http://localhost:11434/v1", api_key_env: "TEST_PURSER_API_KEY"}
models:
  fast: {provider: fakeprov, name: fake-model-v1, prices: {input: 0, cache_write: 0, cached: 0, output: 0}}
roles:
  implementer: {local: fast}
`)
		prov := &fakeProvider{
			steps: []scriptedStep{{reply: Reply{Text: "env recorded", InputTokens: 12, OutputTokens: 6}}},
		}
		t.Setenv("PURSER_MODEL_RECORD", recordDir)
		t.Setenv("PURSER_MODEL_REPLAY", "")
		gw, err := NewFromEnv(yamlPath, map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
		})
		if err != nil {
			t.Fatalf("NewFromEnv record: %v", err)
		}
		req := simpleRequest()
		if _, err := gw.Complete(context.Background(), req); err != nil {
			t.Fatalf("Complete via NewFromEnv record: %v", err)
		}
		wantKey := ReplayKey("fakeprov", "fake-model-v1", req)
		if _, err := os.Stat(filepath.Join(recordDir, wantKey+".json")); err != nil {
			t.Fatalf("expected recorded file %s.json via PURSER_MODEL_RECORD: %v", wantKey, err)
		}
	})

	t.Run("record_writes_one_file_per_successful_call_including_repair", func(t *testing.T) {
		defer guard(t)
		recordDir := t.TempDir()
		cfg := singleModelConfig(Prices{Input: 3000000, Output: 15000000})
		sr := &sleepRecorder{}
		prov := &fakeProvider{
			steps: []scriptedStep{
				// Failed retry must not produce a record file.
				{err: &Error{Code: "throttled", Detail: "slow down"}},
				// Successful first call with invalid JSON for schema.
				{reply: Reply{Text: `{}`, InputTokens: 100, OutputTokens: 10}},
				// Successful repair call with valid JSON.
				{reply: Reply{Text: `{"a": 7}`, InputTokens: 200, OutputTokens: 20}},
			},
		}
		recGW, err := New(cfg, map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
		}, Options{
			RecordDir: recordDir,
			Sleep:     sr.sleep,
			Jitter:    func() float64 { return 0.5 },
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		req := Request{
			Role:        "implementer",
			Tier:        "local",
			Messages:    []Message{{Role: "user", Content: "emit a"}},
			Schema:      []byte(`{"type":"object","required":["a"],"properties":{"a":{"type":"integer"}}}`),
			MaxTokens:   64,
			Temperature: 0,
		}
		recResp, err := recGW.Complete(context.Background(), req)
		if err != nil {
			t.Fatalf("Complete record with repair: %v", err)
		}

		entries, err := os.ReadDir(recordDir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		if len(entries) != 2 {
			t.Fatalf("expected 2 record files (initial + repair), got %d", len(entries))
		}
		firstKey := ReplayKey("fakeprov", "fake-model-v1", prov.callAt(1).req)
		repairKey := ReplayKey("fakeprov", "fake-model-v1", prov.callAt(2).req)
		if firstKey == repairKey {
			t.Fatalf("expected distinct ReplayKeys for initial and repair calls")
		}
		wantRecords := []struct {
			key   string
			req   Request
			reply refRecordReply
		}{
			{
				key: firstKey,
				req: prov.callAt(1).req,
				reply: refRecordReply{
					Text:             `{}`,
					InputTokens:      100,
					CacheWriteTokens: 0,
					CachedTokens:     0,
					OutputTokens:     10,
				},
			},
			{
				key: repairKey,
				req: prov.callAt(2).req,
				reply: refRecordReply{
					Text:             `{"a": 7}`,
					InputTokens:      200,
					CacheWriteTokens: 0,
					CachedTokens:     0,
					OutputTokens:     20,
				},
			},
		}
		for _, wr := range wantRecords {
			recBytes, err := os.ReadFile(filepath.Join(recordDir, wr.key+".json"))
			if err != nil {
				t.Fatalf("expected record file %s.json: %v", wr.key, err)
			}
			assertRecordFileExact(t, recBytes, refRecordFile{
				Key:      wr.key,
				Provider: "fakeprov",
				Model:    "fake-model-v1",
				Request:  refReplayKeyInput(t, "fakeprov", "fake-model-v1", wr.req),
				Reply:    wr.reply,
			})
		}

		// Replay the recorded repair flow without any provider factory.
		repGW, err := New(cfg, nil, Options{ReplayDir: recordDir})
		if err != nil {
			t.Fatalf("New replay: %v", err)
		}
		repResp, err := repGW.Complete(context.Background(), req)
		if err != nil {
			t.Fatalf("Complete replay with repair: %v", err)
		}
		if repResp.Text != recResp.Text {
			t.Fatalf("replay Text=%q, want %q", repResp.Text, recResp.Text)
		}
		assertJSONInt(t, repResp.JSON["a"], 7)
		if repResp.Usage.InputTokens != 300 || repResp.Usage.OutputTokens != 30 ||
			repResp.Usage.USDMicros != recResp.Usage.USDMicros || repResp.Usage.Calls != 2 {
			t.Fatalf("unexpected replay repair usage: %+v (rec: %+v)", repResp.Usage, recResp.Usage)
		}
	})

	t.Run("rejected_initial_reply_writes_no_record_file", func(t *testing.T) {
		defer guard(t)
		cases := []struct {
			name   string
			prices Prices
			reply  Reply
		}{
			{
				name:   "negative_token_count",
				prices: Prices{Input: 3000000, Output: 15000000},
				reply:  Reply{Text: "ok", InputTokens: -1, OutputTokens: 1},
			},
			{
				name:   "unrepresentable_charge",
				prices: Prices{Input: 1000000000000, Output: 0},
				reply:  Reply{Text: "ok", InputTokens: 9223372036855, OutputTokens: 1},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				defer guard(t)
				recordDir := t.TempDir()
				clk := newFakeClock(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
				sr := &sleepRecorder{clock: clk}
				prov := &fakeProvider{
					clock: clk,
					steps: []scriptedStep{
						{reply: tc.reply, advance: 19 * time.Millisecond},
						{reply: Reply{Text: "should not retry", InputTokens: 1, OutputTokens: 1}},
					},
				}
				gw, err := New(singleModelConfig(tc.prices), map[string]Factory{
					"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
				}, Options{
					RecordDir: recordDir,
					Sleep:     sr.sleep,
					Jitter:    func() float64 { return 0.5 },
					Now:       clk.now,
				})
				if err != nil {
					t.Fatalf("New: %v", err)
				}

				_, err = gw.Complete(context.Background(), simpleRequest())
				me := requireErrorCode(t, err, "bad_reply")
				if prov.callCount() != 1 || len(sr.recorded()) != 0 {
					t.Fatalf("expected 1 call and 0 sleeps on bad_reply, got calls=%d sleeps=%v", prov.callCount(), sr.recorded())
				}
				wantUsage := Usage{
					Provider: "fakeprov",
					Model:    "fake-model-v1",
					Latency:  19 * time.Millisecond,
					Calls:    1,
				}
				if me.Usage != wantUsage {
					t.Fatalf("bad_reply Usage mismatch:\ngot:  %+v\nwant: %+v", me.Usage, wantUsage)
				}
				entries, err := os.ReadDir(recordDir)
				if err != nil {
					t.Fatalf("ReadDir: %v", err)
				}
				if len(entries) != 0 {
					t.Fatalf("expected 0 record files for rejected initial reply, got %d", len(entries))
				}
			})
		}
	})

	t.Run("rejected_repair_reply_keeps_only_accepted_initial_record", func(t *testing.T) {
		defer guard(t)
		recordDir := t.TempDir()
		clk := newFakeClock(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
		prov := &fakeProvider{
			clock: clk,
			steps: []scriptedStep{
				{reply: Reply{Text: `{}`, InputTokens: math.MaxInt64, OutputTokens: 1}, advance: 15 * time.Millisecond},
				{reply: Reply{Text: `{"a":1}`, InputTokens: 1, OutputTokens: 1}, advance: 25 * time.Millisecond},
			},
		}
		gw, err := New(singleModelConfig(Prices{}), map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
		}, Options{
			RecordDir: recordDir,
			Now:       clk.now,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		req := simpleRequest()
		req.Schema = []byte(`{"type":"object","required":["a"]}`)
		_, err = gw.Complete(context.Background(), req)
		me := requireErrorCode(t, err, "bad_reply")

		wantUsage := Usage{
			Provider:     "fakeprov",
			Model:        "fake-model-v1",
			InputTokens:  math.MaxInt64,
			OutputTokens: 1,
			USDMicros:    0,
			Latency:      40 * time.Millisecond,
			Calls:        2,
		}
		if me.Usage != wantUsage {
			t.Fatalf("bad_reply Usage mismatch:\ngot:  %+v\nwant: %+v", me.Usage, wantUsage)
		}

		entries, err := os.ReadDir(recordDir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		firstKey := ReplayKey("fakeprov", "fake-model-v1", prov.callAt(0).req)
		if len(entries) != 1 || entries[0].Name() != firstKey+".json" {
			names := make([]string, len(entries))
			for i, e := range entries {
				names[i] = e.Name()
			}
			t.Fatalf("RecordDir files = %v, want only accepted initial record [%s.json]", names, firstKey)
		}
		recBytes, err := os.ReadFile(filepath.Join(recordDir, firstKey+".json"))
		if err != nil {
			t.Fatalf("ReadFile initial record: %v", err)
		}
		assertRecordFileExact(t, recBytes, refRecordFile{
			Key:      firstKey,
			Provider: "fakeprov",
			Model:    "fake-model-v1",
			Request:  refReplayKeyInput(t, "fakeprov", "fake-model-v1", prov.callAt(0).req),
			Reply: refRecordReply{
				Text:             `{}`,
				InputTokens:      math.MaxInt64,
				CacheWriteTokens: 0,
				CachedTokens:     0,
				OutputTokens:     1,
			},
		})
	})
}

func TestAC4_StructuredOutputValidBareAndFenced(t *testing.T) {
	defer guard(t)

	schema := []byte(`{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"type": "object",
		"required": ["a", "email"],
		"additionalProperties": false,
		"properties": {
			"a": {"type": "integer"},
			"email": {"type": "string", "format": "email"}
		}
	}`)

	cases := []struct {
		name string
		text string
	}{
		{name: "bare_json", text: `{"a": 1, "email": "dev@example.com"}`},
		{name: "bare_json_with_whitespace", text: "\n  {\"a\": 1, \"email\": \"dev@example.com\"}  \n"},
		{name: "markdown_json_fence", text: "```json\n{\"a\": 1, \"email\": \"dev@example.com\"}\n```"},
		{name: "markdown_plain_fence", text: "```\n{\"a\": 1, \"email\": \"dev@example.com\"}\n```"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			prov := &fakeProvider{
				steps: []scriptedStep{
					{reply: Reply{Text: tc.text, InputTokens: 50, OutputTokens: 20}},
				},
			}
			gw, err := New(singleModelConfig(Prices{}), map[string]Factory{
				"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
			}, Options{})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			req := simpleRequest()
			req.Schema = schema
			resp, err := gw.Complete(context.Background(), req)
			if err != nil {
				t.Fatalf("Complete: %v", err)
			}
			if prov.callCount() != 1 || resp.Usage.Calls != 1 {
				t.Fatalf("expected 1 provider call, got provider=%d usage=%d", prov.callCount(), resp.Usage.Calls)
			}
			if resp.Text != tc.text {
				t.Fatalf("got Text=%q, want %q", resp.Text, tc.text)
			}
			assertJSONInt(t, resp.JSON["a"], 1)
			if resp.JSON["email"] != "dev@example.com" {
				t.Fatalf("got JSON[email]=%v, want dev@example.com", resp.JSON["email"])
			}
		})
	}
}

func TestAC4_StructuredOutputRepairAndViolation(t *testing.T) {
	defer guard(t)

	const (
		repairPrefix = "The previous reply did not satisfy the JSON Schema: "
		repairSuffix = ". Reply with only the corrected JSON object."
	)

	repairSuccessCases := []struct {
		name       string
		schema     string
		firstReply string
		fixedReply string
		wantKey    string
		wantVal    any
	}{
		{
			name:       "contract_example_missing_required",
			schema:     `{"type":"object","required":["a"]}`,
			firstReply: `{}`,
			fixedReply: `{"a": 1}`,
			wantKey:    "a",
			wantVal:    int64(1),
		},
		{
			name:       "invalid_json_syntax",
			schema:     `{"type":"object","required":["a"]}`,
			firstReply: `not valid json at all`,
			fixedReply: `{"a": 2}`,
			wantKey:    "a",
			wantVal:    int64(2),
		},
		{
			name:       "json_array_instead_of_object",
			schema:     `{"type":"object","required":["a"]}`,
			firstReply: `[1, 2, 3]`,
			fixedReply: `{"a": 3}`,
			wantKey:    "a",
			wantVal:    int64(3),
		},
		{
			name:       "format_assertion_email",
			schema:     `{"type":"object","required":["email"],"properties":{"email":{"type":"string","format":"email"}}}`,
			firstReply: `{"email":"not-an-email"}`,
			fixedReply: `{"email":"ok@example.com"}`,
			wantKey:    "email",
			wantVal:    "ok@example.com",
		},
		{
			name:       "prose_outside_fence",
			schema:     `{"type":"object","required":["a"]}`,
			firstReply: "Here is your object:\n```json\n{\"a\": 4}\n```",
			fixedReply: `{"a": 4}`,
			wantKey:    "a",
			wantVal:    int64(4),
		},
	}

	for _, tc := range repairSuccessCases {
		t.Run("repair_succeeds_"+tc.name, func(t *testing.T) {
			defer guard(t)
			prov := &fakeProvider{
				steps: []scriptedStep{
					{reply: Reply{Text: tc.firstReply, InputTokens: 100, CacheWriteTokens: 10, CachedTokens: 5, OutputTokens: 20}},
					{reply: Reply{Text: tc.fixedReply, InputTokens: 150, CacheWriteTokens: 0, CachedTokens: 25, OutputTokens: 30}},
				},
			}
			gw, err := New(singleModelConfig(Prices{Input: 3000000, Output: 15000000}), map[string]Factory{
				"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
			}, Options{})
			if err != nil {
				t.Fatalf("New: %v", err)
			}

			origMsgs := []Message{{Role: "user", Content: "produce object"}}
			req := Request{
				Role:         "implementer",
				Tier:         "local",
				StablePrefix: "stable",
				System:       "sys",
				Messages:     origMsgs,
				Schema:       []byte(tc.schema),
				MaxTokens:    128,
				Temperature:  0.25,
				WorkID:       "W-repair",
			}
			origSnap := req
			origSnap.Messages = append([]Message(nil), req.Messages...)
			origSnap.Schema = append([]byte(nil), req.Schema...)

			resp, err := gw.Complete(context.Background(), req)
			if err != nil {
				t.Fatalf("Complete: %v", err)
			}
			if prov.callCount() != 2 || resp.Usage.Calls != 2 {
				t.Fatalf("expected 2 calls (initial + repair), got provider=%d usage=%d", prov.callCount(), resp.Usage.Calls)
			}
			if !reflect.DeepEqual(req, origSnap) {
				t.Fatalf("caller request was mutated:\ngot:  %+v\nwant: %+v", req, origSnap)
			}

			// Verify repair call targets the same model and carries the full original
			// request plus the contract's two repair messages.
			if prov.callAt(1).model != prov.callAt(0).model {
				t.Fatalf("repair call model = %q, want %q", prov.callAt(1).model, prov.callAt(0).model)
			}
			repairReq := prov.callAt(1).req
			wantMsgCount := len(origSnap.Messages) + 2
			if len(repairReq.Messages) != wantMsgCount {
				t.Fatalf("repair request got %d messages, want %d", len(repairReq.Messages), wantMsgCount)
			}
			gotRepairBase := repairReq
			gotRepairBase.Messages = append([]Message(nil), repairReq.Messages[:len(origSnap.Messages)]...)
			if !reflect.DeepEqual(gotRepairBase, origSnap) {
				t.Fatalf("repair request base mismatch:\ngot:  %+v\nwant: %+v", gotRepairBase, origSnap)
			}
			wantAssist := Message{Role: "assistant", Content: tc.firstReply}
			if repairReq.Messages[len(origSnap.Messages)] != wantAssist {
				t.Fatalf("repair assistant message = %+v, want %+v", repairReq.Messages[len(origSnap.Messages)], wantAssist)
			}
			userMsg := repairReq.Messages[len(origSnap.Messages)+1]
			if userMsg.Role != "user" {
				t.Fatalf("repair user message role = %q, want user", userMsg.Role)
			}
			if !strings.HasPrefix(userMsg.Content, repairPrefix) || !strings.HasSuffix(userMsg.Content, repairSuffix) {
				t.Fatalf("repair user message = %q, want prefix %q and suffix %q", userMsg.Content, repairPrefix, repairSuffix)
			}
			mid := strings.TrimSuffix(strings.TrimPrefix(userMsg.Content, repairPrefix), repairSuffix)
			if strings.TrimSpace(mid) == "" {
				t.Fatalf("repair user message has empty validation error: %q", userMsg.Content)
			}

			if resp.Text != tc.fixedReply {
				t.Fatalf("got Text=%q, want %q", resp.Text, tc.fixedReply)
			}
			switch want := tc.wantVal.(type) {
			case int64:
				assertJSONInt(t, resp.JSON[tc.wantKey], want)
			case string:
				if resp.JSON[tc.wantKey] != want {
					t.Fatalf("got JSON[%q]=%v, want %q", tc.wantKey, resp.JSON[tc.wantKey], want)
				}
			}
			if resp.Usage.InputTokens != 250 || resp.Usage.CacheWriteTokens != 10 ||
				resp.Usage.CachedTokens != 30 || resp.Usage.OutputTokens != 50 {
				t.Fatalf("unexpected summed usage: %+v", resp.Usage)
			}
		})
	}

	t.Run("second_failure_is_schema_violation_with_summed_usage", func(t *testing.T) {
		defer guard(t)
		clk := newFakeClock(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
		prov := &fakeProvider{
			clock: clk,
			steps: []scriptedStep{
				{reply: Reply{Text: `{}`, InputTokens: 400, CacheWriteTokens: 100, CachedTokens: 50, OutputTokens: 40}, advance: 15 * time.Millisecond},
				{reply: Reply{Text: `still bad`, InputTokens: 600, CacheWriteTokens: 0, CachedTokens: 150, OutputTokens: 60}, advance: 25 * time.Millisecond},
				// Must never reach a 3rd call.
				{reply: Reply{Text: `{"a": 1}`, InputTokens: 999, OutputTokens: 999}},
			},
		}
		prices := Prices{Input: 3000000, CacheWrite: 3750000, Cached: 300000, Output: 15000000}
		gw, err := New(singleModelConfig(prices), map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
		}, Options{Now: clk.now})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		req := simpleRequest()
		req.Schema = []byte(`{"type":"object","required":["a"]}`)
		_, err = gw.Complete(context.Background(), req)
		me := requireErrorCode(t, err, "schema_violation")

		if prov.callCount() != 2 {
			t.Fatalf("expected exactly 2 calls (initial + 1 repair), got %d", prov.callCount())
		}
		// Summed tokens: Input=1000, CacheWrite=100, Cached=200, Output=100
		// Price sum: 1000*3e6 + 100*3.75e6 + 200*3e5 + 100*15e6 = 4935e6 -> 4935 micros.
		wantUsage := Usage{
			Provider:         "fakeprov",
			Model:            "fake-model-v1",
			InputTokens:      1000,
			CacheWriteTokens: 100,
			CachedTokens:     200,
			OutputTokens:     100,
			USDMicros:        4935,
			Latency:          40 * time.Millisecond,
			Calls:            2,
		}
		if me.Usage != wantUsage {
			t.Fatalf("schema_violation Usage mismatch:\ngot:  %+v\nwant: %+v", me.Usage, wantUsage)
		}
	})
}

func TestAC5_RetriesAndBackoff(t *testing.T) {
	defer guard(t)

	t.Run("throttled_twice_then_succeeds_exact_sleeps", func(t *testing.T) {
		defer guard(t)
		clk := newFakeClock(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
		sr := &sleepRecorder{clock: clk}
		prov := &fakeProvider{
			clock: clk,
			steps: []scriptedStep{
				{err: &Error{Code: "throttled", Detail: "429"}, advance: 10 * time.Millisecond},
				{err: &Error{Code: "throttled", Detail: "429"}, advance: 10 * time.Millisecond},
				{reply: Reply{Text: "ok", InputTokens: 10, OutputTokens: 5}, advance: 10 * time.Millisecond},
			},
		}
		gw, err := New(singleModelConfig(Prices{}), map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
		}, Options{
			Sleep:  sr.sleep,
			Jitter: seqJitter(0.25, 0.75),
			Now:    clk.now,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		resp, err := gw.Complete(context.Background(), simpleRequest())
		if err != nil {
			t.Fatalf("Complete: %v", err)
		}
		if resp.Text != "ok" || resp.Usage.Calls != 3 {
			t.Fatalf("got resp=%+v, want Text=ok Calls=3", resp)
		}
		// n=2: 500ms * 1 * (0.5 + 0.25) = 375ms
		// n=3: 500ms * 2 * (0.5 + 0.75) = 1250ms
		wantSleeps := []time.Duration{375 * time.Millisecond, 1250 * time.Millisecond}
		if !reflect.DeepEqual(sr.recorded(), wantSleeps) {
			t.Fatalf("sleeps = %v, want %v", sr.recorded(), wantSleeps)
		}
		wantLatency := 30*time.Millisecond + 375*time.Millisecond + 1250*time.Millisecond
		if resp.Usage.Latency != wantLatency {
			t.Fatalf("Latency = %v, want %v", resp.Usage.Latency, wantLatency)
		}
	})

	t.Run("exhausts_three_calls_no_sleep_after_third", func(t *testing.T) {
		defer guard(t)
		sr := &sleepRecorder{}
		prov := &fakeProvider{
			steps: []scriptedStep{
				{err: &Error{Code: "provider_unavailable", Detail: "503"}},
				{err: &Error{Code: "throttled", Detail: "429"}},
				{err: &Error{Code: "provider_unavailable", Detail: "502"}},
				{reply: Reply{Text: "unreachable", InputTokens: 1, OutputTokens: 1}},
			},
		}
		gw, err := New(singleModelConfig(Prices{}), map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
		}, Options{
			Sleep:  sr.sleep,
			Jitter: func() float64 { return 0.0 },
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		_, err = gw.Complete(context.Background(), simpleRequest())
		me := requireErrorCode(t, err, "provider_unavailable")
		if prov.callCount() != 3 || me.Usage.Calls != 3 {
			t.Fatalf("expected 3 calls, got provider=%d usage=%d", prov.callCount(), me.Usage.Calls)
		}
		wantSleeps := []time.Duration{250 * time.Millisecond, 500 * time.Millisecond}
		if !reflect.DeepEqual(sr.recorded(), wantSleeps) {
			t.Fatalf("sleeps = %v, want %v", sr.recorded(), wantSleeps)
		}
	})

	t.Run("separate_retry_budgets_for_request_and_repair_max_six_calls", func(t *testing.T) {
		defer guard(t)
		sr := &sleepRecorder{}
		prov := &fakeProvider{
			steps: []scriptedStep{
				// Logical request 1: 2 transient failures + 1 reply violating schema
				{err: &Error{Code: "throttled", Detail: "r1-1"}},
				{err: &Error{Code: "provider_unavailable", Detail: "r1-2"}},
				{reply: Reply{Text: `{}`, InputTokens: 100, OutputTokens: 10}},
				// Logical request 2 (repair): 2 transient failures + 1 valid reply
				{err: &Error{Code: "provider_unavailable", Detail: "r2-1"}},
				{err: &Error{Code: "throttled", Detail: "r2-2"}},
				{reply: Reply{Text: `{"a": 42}`, InputTokens: 200, OutputTokens: 20}},
			},
		}
		gw, err := New(singleModelConfig(Prices{}), map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
		}, Options{
			Sleep:  sr.sleep,
			Jitter: func() float64 { return 0.5 },
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		req := simpleRequest()
		req.Schema = []byte(`{"type":"object","required":["a"]}`)
		resp, err := gw.Complete(context.Background(), req)
		if err != nil {
			t.Fatalf("Complete: %v", err)
		}
		if prov.callCount() != 6 || resp.Usage.Calls != 6 {
			t.Fatalf("expected 6 calls, got provider=%d usage=%d", prov.callCount(), resp.Usage.Calls)
		}
		assertJSONInt(t, resp.JSON["a"], 42)
		if resp.Usage.InputTokens != 300 || resp.Usage.OutputTokens != 30 {
			t.Fatalf("unexpected tokens: %+v", resp.Usage)
		}
		// Backoff resets for repair logical request: [500ms, 1s, 500ms, 1s] with jitter=0.5.
		wantSleeps := []time.Duration{
			500 * time.Millisecond,
			1000 * time.Millisecond,
			500 * time.Millisecond,
			1000 * time.Millisecond,
		}
		if !reflect.DeepEqual(sr.recorded(), wantSleeps) {
			t.Fatalf("sleeps = %v, want %v", sr.recorded(), wantSleeps)
		}
	})

	t.Run("repair_exhausts_retries_preserves_initial_usage", func(t *testing.T) {
		defer guard(t)
		sr := &sleepRecorder{}
		prov := &fakeProvider{
			steps: []scriptedStep{
				{reply: Reply{Text: `{}`, InputTokens: 1000, OutputTokens: 100}},
				{err: &Error{Code: "throttled", Detail: "r2-1"}},
				{err: &Error{Code: "throttled", Detail: "r2-2"}},
				{err: &Error{Code: "throttled", Detail: "r2-3"}},
			},
		}
		gw, err := New(singleModelConfig(Prices{Input: 3000000, Output: 15000000}), map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
		}, Options{
			Sleep:  sr.sleep,
			Jitter: func() float64 { return 0.5 },
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		req := simpleRequest()
		req.Schema = []byte(`{"type":"object","required":["a"]}`)
		_, err = gw.Complete(context.Background(), req)
		me := requireErrorCode(t, err, "throttled")
		if prov.callCount() != 4 || me.Usage.Calls != 4 {
			t.Fatalf("expected 4 calls, got provider=%d usage=%d", prov.callCount(), me.Usage.Calls)
		}
		if me.Usage.InputTokens != 1000 || me.Usage.OutputTokens != 100 || me.Usage.USDMicros != 4500 {
			t.Fatalf("expected initial call usage preserved on repair failure, got %+v", me.Usage)
		}
	})
}

func TestAC5_DeadlineAndCancellation(t *testing.T) {
	defer guard(t)

	// Anchor fake clock 1 hour in the future so context.WithDeadline never expires
	// on the wall clock while fake Now controls exact deadline arithmetic.
	futureBase := func() time.Time { return time.Now().UTC().Add(time.Hour) }

	t.Run("sleep_ending_at_deadline_returns_last_error_at_once", func(t *testing.T) {
		defer guard(t)
		base := futureBase()
		clk := newFakeClock(base)
		sr := &sleepRecorder{clock: clk}
		prov := &fakeProvider{
			steps: []scriptedStep{
				{err: &Error{Code: "throttled", Detail: "limit"}},
				{reply: Reply{Text: "should not reach", InputTokens: 1, OutputTokens: 1}},
			},
		}
		gw, err := New(singleModelConfig(Prices{}), map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
		}, Options{
			Sleep:  sr.sleep,
			Jitter: func() float64 { return 0.5 }, // sleep = 500ms
			Now:    clk.now,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		ctx, cancel := context.WithDeadline(context.Background(), base.Add(500*time.Millisecond))
		defer cancel()

		_, err = gw.Complete(ctx, simpleRequest())
		me := requireErrorCode(t, err, "throttled")
		if prov.callCount() != 1 || me.Usage.Calls != 1 {
			t.Fatalf("expected 1 call, got provider=%d usage=%d", prov.callCount(), me.Usage.Calls)
		}
		if len(sr.recorded()) != 0 {
			t.Fatalf("expected 0 sleeps when sleep ends at deadline, got %v", sr.recorded())
		}
	})

	t.Run("sleep_ending_past_deadline_returns_last_error_at_once", func(t *testing.T) {
		defer guard(t)
		base := futureBase()
		clk := newFakeClock(base)
		sr := &sleepRecorder{clock: clk}
		prov := &fakeProvider{
			steps: []scriptedStep{
				{err: &Error{Code: "provider_unavailable", Detail: "down"}},
			},
		}
		gw, err := New(singleModelConfig(Prices{}), map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
		}, Options{
			Sleep:  sr.sleep,
			Jitter: func() float64 { return 0.5 }, // sleep = 500ms
			Now:    clk.now,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		ctx, cancel := context.WithDeadline(context.Background(), base.Add(400*time.Millisecond))
		defer cancel()

		_, err = gw.Complete(ctx, simpleRequest())
		me := requireErrorCode(t, err, "provider_unavailable")
		if prov.callCount() != 1 || me.Usage.Calls != 1 {
			t.Fatalf("expected 1 call, got provider=%d usage=%d", prov.callCount(), me.Usage.Calls)
		}
		if len(sr.recorded()) != 0 {
			t.Fatalf("expected 0 sleeps when sleep ends past deadline, got %v", sr.recorded())
		}
	})

	t.Run("first_sleep_fits_second_sleep_past_deadline", func(t *testing.T) {
		defer guard(t)
		base := futureBase()
		clk := newFakeClock(base)
		sr := &sleepRecorder{clock: clk}
		prov := &fakeProvider{
			clock: clk,
			steps: []scriptedStep{
				{err: &Error{Code: "throttled", Detail: "first"}},
				{err: &Error{Code: "provider_unavailable", Detail: "second"}},
				{reply: Reply{Text: "too late", InputTokens: 1, OutputTokens: 1}},
			},
		}
		gw, err := New(singleModelConfig(Prices{}), map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
		}, Options{
			Sleep:  sr.sleep,
			Jitter: func() float64 { return 0.5 }, // sleeps: 500ms, then 1000ms
			Now:    clk.now,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		// Deadline at +1200ms: first sleep (+500ms) fits, second (+500ms+1000ms=1500ms) does not.
		ctx, cancel := context.WithDeadline(context.Background(), base.Add(1200*time.Millisecond))
		defer cancel()

		_, err = gw.Complete(ctx, simpleRequest())
		me := requireErrorCode(t, err, "provider_unavailable")
		if prov.callCount() != 2 || me.Usage.Calls != 2 {
			t.Fatalf("expected 2 calls, got provider=%d usage=%d", prov.callCount(), me.Usage.Calls)
		}
		wantSleeps := []time.Duration{500 * time.Millisecond}
		if !reflect.DeepEqual(sr.recorded(), wantSleeps) {
			t.Fatalf("sleeps = %v, want %v", sr.recorded(), wantSleeps)
		}
	})

	t.Run("already_canceled_context", func(t *testing.T) {
		defer guard(t)
		prov := &fakeProvider{
			steps: []scriptedStep{{reply: Reply{Text: "ok", InputTokens: 1, OutputTokens: 1}}},
		}
		gw, err := New(singleModelConfig(Prices{}), map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
		}, Options{})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err = gw.Complete(ctx, simpleRequest())
		assertErrorCode(t, err, "canceled")
		if prov.callCount() != 0 {
			t.Fatalf("expected 0 calls for canceled context, got %d", prov.callCount())
		}
	})

	t.Run("already_expired_deadline_context", func(t *testing.T) {
		defer guard(t)
		prov := &fakeProvider{
			steps: []scriptedStep{{reply: Reply{Text: "ok", InputTokens: 1, OutputTokens: 1}}},
		}
		gw, err := New(singleModelConfig(Prices{}), map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
		}, Options{})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		_, err = gw.Complete(ctx, simpleRequest())
		assertErrorCode(t, err, "deadline_exceeded")
		if prov.callCount() != 0 {
			t.Fatalf("expected 0 calls for expired deadline context, got %d", prov.callCount())
		}
	})

	t.Run("canceled_during_sleep", func(t *testing.T) {
		defer guard(t)
		ctx, cancel := context.WithCancel(context.Background())
		sr := &sleepRecorder{
			onSleep: func(c context.Context, _ time.Duration) error {
				cancel()
				return c.Err()
			},
		}
		prov := &fakeProvider{
			steps: []scriptedStep{
				{err: &Error{Code: "throttled", Detail: "429"}},
				{reply: Reply{Text: "should not reach", InputTokens: 1, OutputTokens: 1}},
			},
		}
		gw, err := New(singleModelConfig(Prices{}), map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
		}, Options{
			Sleep:  sr.sleep,
			Jitter: func() float64 { return 0.5 },
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		_, err = gw.Complete(ctx, simpleRequest())
		me := requireErrorCode(t, err, "canceled")
		if prov.callCount() != 1 || me.Usage.Calls != 1 {
			t.Fatalf("expected 1 call before cancel during sleep, got provider=%d usage=%d", prov.callCount(), me.Usage.Calls)
		}
	})
}

func TestAC5_NonRetryableErrors(t *testing.T) {
	defer guard(t)

	for _, code := range []string{"bad_request", "bad_reply"} {
		t.Run("no_retry_on_"+code, func(t *testing.T) {
			defer guard(t)
			sr := &sleepRecorder{}
			prov := &fakeProvider{
				steps: []scriptedStep{
					{err: &Error{Code: code, Detail: "provider rejected"}},
					{reply: Reply{Text: "should not retry", InputTokens: 1, OutputTokens: 1}},
				},
			}
			gw, err := New(singleModelConfig(Prices{}), map[string]Factory{
				"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
			}, Options{
				Sleep:  sr.sleep,
				Jitter: func() float64 { return 0.5 },
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}

			_, err = gw.Complete(context.Background(), simpleRequest())
			me := requireErrorCode(t, err, code)
			if prov.callCount() != 1 || me.Usage.Calls != 1 {
				t.Fatalf("expected 1 call with no retry on %s, got provider=%d usage=%d", code, prov.callCount(), me.Usage.Calls)
			}
			if len(sr.recorded()) != 0 {
				t.Fatalf("expected 0 sleeps on %s, got %v", code, sr.recorded())
			}
		})
	}
}

func TestAC6_PricingAndUsage(t *testing.T) {
	defer guard(t)

	t.Run("single_call_pricing_and_rounding", func(t *testing.T) {
		defer guard(t)
		cases := []struct {
			name      string
			prices    Prices
			reply     Reply
			wantMicro int64
		}{
			{
				name:      "contract_example",
				prices:    Prices{Input: 3000000, Output: 15000000},
				reply:     Reply{Text: "ok", InputTokens: 1000, OutputTokens: 100},
				wantMicro: 4500,
			},
			{
				name:      "all_four_categories",
				prices:    Prices{Input: 3000000, CacheWrite: 3750000, Cached: 300000, Output: 15000000},
				reply:     Reply{Text: "ok", InputTokens: 1000, CacheWriteTokens: 200, CachedTokens: 500, OutputTokens: 100},
				wantMicro: 5400,
			},
			{
				name:      "round_down_below_half",
				prices:    Prices{Input: 499999},
				reply:     Reply{Text: "ok", InputTokens: 1, OutputTokens: 1},
				wantMicro: 0,
			},
			{
				name:      "round_half_up_at_0_5",
				prices:    Prices{Input: 500000},
				reply:     Reply{Text: "ok", InputTokens: 1, OutputTokens: 1},
				wantMicro: 1,
			},
			{
				name:      "round_half_up_at_2_5_not_half_to_even",
				prices:    Prices{Input: 2500000},
				reply:     Reply{Text: "ok", InputTokens: 1, OutputTokens: 1},
				wantMicro: 3,
			},
			{
				name:      "zero_prices",
				prices:    Prices{},
				reply:     Reply{Text: "ok", InputTokens: 50000, OutputTokens: 10000},
				wantMicro: 0,
			},
			{
				name:      "overflow_free_exact_big_product",
				prices:    Prices{Input: 1000000000000, Output: 500000},
				reply:     Reply{Text: "ok", InputTokens: 10000000, OutputTokens: 1},
				wantMicro: 10000000000001,
			},
			{
				name:      "overflow_free_all_four_max_prices",
				prices:    Prices{Input: 1000000000000, CacheWrite: 1000000000000, Cached: 1000000000000, Output: 1000000000000},
				reply:     Reply{Text: "ok", InputTokens: 3000000, CacheWriteTokens: 3000000, CachedTokens: 3000000, OutputTokens: 3000000},
				wantMicro: 12000000000000,
			},
			{
				name:      "largest_representable_charge_at_max_price",
				prices:    Prices{Input: 1000000000000, Output: 0},
				reply:     Reply{Text: "ok", InputTokens: 9223372036854, OutputTokens: 1},
				wantMicro: 9223372036854000000,
			},
			{
				name:      "exact_max_int64_charge",
				prices:    Prices{Input: 1000000000000, Output: 775807000000},
				reply:     Reply{Text: "ok", InputTokens: 9223372036854, OutputTokens: 1},
				wantMicro: math.MaxInt64,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				defer guard(t)
				clk := newFakeClock(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
				prov := &fakeProvider{
					clock: clk,
					steps: []scriptedStep{{reply: tc.reply, advance: 37 * time.Millisecond}},
				}
				gw, err := New(singleModelConfig(tc.prices), map[string]Factory{
					"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
				}, Options{Now: clk.now})
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				resp, err := gw.Complete(context.Background(), simpleRequest())
				if err != nil {
					t.Fatalf("Complete: %v", err)
				}
				wantUsage := Usage{
					Provider:         "fakeprov",
					Model:            "fake-model-v1",
					InputTokens:      tc.reply.InputTokens,
					CacheWriteTokens: tc.reply.CacheWriteTokens,
					CachedTokens:     tc.reply.CachedTokens,
					OutputTokens:     tc.reply.OutputTokens,
					USDMicros:        tc.wantMicro,
					Latency:          37 * time.Millisecond,
					Calls:            1,
				}
				if resp.Usage != wantUsage {
					t.Fatalf("Usage mismatch:\ngot:  %+v\nwant: %+v", resp.Usage, wantUsage)
				}
			})
		}
	})

	t.Run("rounded_once_over_summed_tokens_across_repair_call", func(t *testing.T) {
		defer guard(t)
		cases := []struct {
			name      string
			priceIn   int64
			wantMicro int64
		}{
			// Each call is 0.4 micros (would round to 0 individually); summed 0.8 rounds to 1.
			{name: "two_0_4_micro_calls_sum_to_1", priceIn: 400000, wantMicro: 1},
			// Each call is 0.6 micros (would round to 1 individually -> 2); summed 1.2 rounds to 1.
			{name: "two_0_6_micro_calls_sum_to_1", priceIn: 600000, wantMicro: 1},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				defer guard(t)
				sr := &sleepRecorder{}
				prov := &fakeProvider{
					steps: []scriptedStep{
						{err: &Error{Code: "throttled", Detail: "retry me"}},
						{reply: Reply{Text: `{}`, InputTokens: 1, OutputTokens: 1}},
						{reply: Reply{Text: `{"a": 1}`, InputTokens: 1, OutputTokens: 1}},
					},
				}
				gw, err := New(singleModelConfig(Prices{Input: tc.priceIn}), map[string]Factory{
					"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
				}, Options{
					Sleep:  sr.sleep,
					Jitter: func() float64 { return 0.5 },
				})
				if err != nil {
					t.Fatalf("New: %v", err)
				}

				req := simpleRequest()
				req.Schema = []byte(`{"type":"object","required":["a"]}`)
				resp, err := gw.Complete(context.Background(), req)
				if err != nil {
					t.Fatalf("Complete: %v", err)
				}
				if resp.Usage.USDMicros != tc.wantMicro {
					t.Fatalf("got USDMicros=%d, want %d", resp.Usage.USDMicros, tc.wantMicro)
				}
				if resp.Usage.InputTokens != 2 || resp.Usage.OutputTokens != 2 {
					t.Fatalf("got tokens in=%d out=%d, want 2/2", resp.Usage.InputTokens, resp.Usage.OutputTokens)
				}
				if resp.Usage.Calls != 3 {
					t.Fatalf("got Calls=%d, want 3 (1 failed retry + 1 initial + 1 repair)", resp.Usage.Calls)
				}
			})
		}
	})
}

func TestAC6_UsageRepresentabilityAndReplay(t *testing.T) {
	defer guard(t)

	const maxPrice = int64(1000000000000)
	overMaxInt64 := strconv.FormatUint(uint64(math.MaxInt64)+1, 10)

	t.Run("first_unrepresentable_charge_at_max_price", func(t *testing.T) {
		defer guard(t)
		recordDir := t.TempDir()
		clk := newFakeClock(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
		sr := &sleepRecorder{clock: clk}
		prov := &fakeProvider{
			clock: clk,
			steps: []scriptedStep{
				{reply: Reply{Text: "ok", InputTokens: 9223372036855, OutputTokens: 1}, advance: 23 * time.Millisecond},
				{reply: Reply{Text: "should not retry", InputTokens: 1, OutputTokens: 1}},
			},
		}
		gw, err := New(singleModelConfig(Prices{Input: maxPrice, Output: 0}), map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
		}, Options{
			RecordDir: recordDir,
			Sleep:     sr.sleep,
			Jitter:    func() float64 { return 0.5 },
			Now:       clk.now,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		_, err = gw.Complete(context.Background(), simpleRequest())
		me := requireErrorCode(t, err, "bad_reply")
		if prov.callCount() != 1 || len(sr.recorded()) != 0 {
			t.Fatalf("expected 1 call and 0 sleeps, got calls=%d sleeps=%v", prov.callCount(), sr.recorded())
		}
		wantUsage := Usage{
			Provider: "fakeprov",
			Model:    "fake-model-v1",
			Latency:  23 * time.Millisecond,
			Calls:    1,
		}
		if me.Usage != wantUsage {
			t.Fatalf("Usage mismatch:\ngot:  %+v\nwant: %+v", me.Usage, wantUsage)
		}
		entries, err := os.ReadDir(recordDir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected 0 record files on bad_reply, got %d", len(entries))
		}
	})

	t.Run("rounding_over_max_int64_is_bad_reply", func(t *testing.T) {
		defer guard(t)
		recordDir := t.TempDir()
		clk := newFakeClock(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
		prov := &fakeProvider{
			clock: clk,
			steps: []scriptedStep{
				{
					reply:   Reply{Text: "ok", InputTokens: 9223372036854, CacheWriteTokens: 1, OutputTokens: 1},
					advance: 11 * time.Millisecond,
				},
			},
		}
		gw, err := New(singleModelConfig(Prices{Input: maxPrice, CacheWrite: 500000, Output: 775807000000}), map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
		}, Options{RecordDir: recordDir, Now: clk.now})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		_, err = gw.Complete(context.Background(), simpleRequest())
		me := requireErrorCode(t, err, "bad_reply")
		wantUsage := Usage{
			Provider: "fakeprov",
			Model:    "fake-model-v1",
			Latency:  11 * time.Millisecond,
			Calls:    1,
		}
		if me.Usage != wantUsage {
			t.Fatalf("Usage mismatch:\ngot:  %+v\nwant: %+v", me.Usage, wantUsage)
		}
		entries, err := os.ReadDir(recordDir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected 0 record files, got %d", len(entries))
		}
	})

	t.Run("negative_or_unrepresentable_initial_reply_rejected_before_schema_validation", func(t *testing.T) {
		defer guard(t)
		cases := []struct {
			name   string
			prices Prices
			reply  Reply
		}{
			{
				name:   "negative_input",
				prices: Prices{Input: 3000000},
				reply:  Reply{Text: `{}`, InputTokens: -1, OutputTokens: 1},
			},
			{
				name:   "negative_cache_write",
				prices: Prices{CacheWrite: 3000000},
				reply:  Reply{Text: `{}`, InputTokens: 1, CacheWriteTokens: -1, OutputTokens: 1},
			},
			{
				name:   "negative_cached",
				prices: Prices{Cached: 3000000},
				reply:  Reply{Text: `{}`, InputTokens: 1, CachedTokens: -1, OutputTokens: 1},
			},
			{
				name:   "negative_output",
				prices: Prices{Output: 3000000},
				reply:  Reply{Text: `{}`, InputTokens: 1, OutputTokens: -1},
			},
			{
				name:   "unrepresentable_charge_with_invalid_schema_reply",
				prices: Prices{Input: maxPrice},
				reply:  Reply{Text: `{}`, InputTokens: 9223372036855, OutputTokens: 1},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				defer guard(t)
				recordDir := t.TempDir()
				clk := newFakeClock(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
				sr := &sleepRecorder{clock: clk}
				prov := &fakeProvider{
					clock: clk,
					steps: []scriptedStep{
						{reply: tc.reply, advance: 13 * time.Millisecond},
						{reply: Reply{Text: `{"a":1}`, InputTokens: 1, OutputTokens: 1}},
					},
				}
				gw, err := New(singleModelConfig(tc.prices), map[string]Factory{
					"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
				}, Options{
					RecordDir: recordDir,
					Sleep:     sr.sleep,
					Jitter:    func() float64 { return 0.5 },
					Now:       clk.now,
				})
				if err != nil {
					t.Fatalf("New: %v", err)
				}

				req := simpleRequest()
				req.Schema = []byte(`{"type":"object","required":["a"]}`)
				_, err = gw.Complete(context.Background(), req)
				me := requireErrorCode(t, err, "bad_reply")
				if prov.callCount() != 1 || len(sr.recorded()) != 0 {
					t.Fatalf("expected no retry or repair on bad_reply, got calls=%d sleeps=%v", prov.callCount(), sr.recorded())
				}
				wantUsage := Usage{
					Provider: "fakeprov",
					Model:    "fake-model-v1",
					Latency:  13 * time.Millisecond,
					Calls:    1,
				}
				if me.Usage != wantUsage {
					t.Fatalf("Usage mismatch:\ngot:  %+v\nwant: %+v", me.Usage, wantUsage)
				}
				entries, err := os.ReadDir(recordDir)
				if err != nil {
					t.Fatalf("ReadDir: %v", err)
				}
				if len(entries) != 0 {
					t.Fatalf("expected 0 record files, got %d", len(entries))
				}
			})
		}
	})

	t.Run("repair_rejection_preserves_prior_accepted_usage_and_record", func(t *testing.T) {
		defer guard(t)
		cases := []struct {
			name      string
			prices    Prices
			first     Reply
			repair    Reply
			wantMicro int64
		}{
			{
				name:      "token_sum_overflow_contract_example",
				prices:    Prices{Input: 0, Output: 0},
				first:     Reply{Text: `{}`, InputTokens: math.MaxInt64, OutputTokens: 1},
				repair:    Reply{Text: `{"a":1}`, InputTokens: 1, OutputTokens: 1},
				wantMicro: 0,
			},
			{
				name:      "charge_overflow_on_repair",
				prices:    Prices{Input: maxPrice, Output: 0},
				first:     Reply{Text: `{}`, InputTokens: 9223372036854, OutputTokens: 1},
				repair:    Reply{Text: `{"a":1}`, InputTokens: 1, OutputTokens: 1},
				wantMicro: 9223372036854000000,
			},
			{
				name:      "negative_repair_tokens",
				prices:    Prices{Input: 3000000, Output: 15000000},
				first:     Reply{Text: `{}`, InputTokens: 1000, OutputTokens: 100},
				repair:    Reply{Text: `{"a":1}`, InputTokens: 100, OutputTokens: -1},
				wantMicro: 4500,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				defer guard(t)
				recordDir := t.TempDir()
				clk := newFakeClock(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
				sr := &sleepRecorder{clock: clk}
				prov := &fakeProvider{
					clock: clk,
					steps: []scriptedStep{
						{reply: tc.first, advance: 15 * time.Millisecond},
						{reply: tc.repair, advance: 25 * time.Millisecond},
						{reply: Reply{Text: `{"a":1}`, InputTokens: 1, OutputTokens: 1}},
					},
				}
				gw, err := New(singleModelConfig(tc.prices), map[string]Factory{
					"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
				}, Options{
					RecordDir: recordDir,
					Sleep:     sr.sleep,
					Jitter:    func() float64 { return 0.5 },
					Now:       clk.now,
				})
				if err != nil {
					t.Fatalf("New: %v", err)
				}

				req := simpleRequest()
				req.Schema = []byte(`{"type":"object","required":["a"]}`)
				_, err = gw.Complete(context.Background(), req)
				me := requireErrorCode(t, err, "bad_reply")
				if prov.callCount() != 2 || len(sr.recorded()) != 0 {
					t.Fatalf("expected 2 calls and 0 sleeps, got calls=%d sleeps=%v", prov.callCount(), sr.recorded())
				}
				wantUsage := Usage{
					Provider:         "fakeprov",
					Model:            "fake-model-v1",
					InputTokens:      tc.first.InputTokens,
					CacheWriteTokens: tc.first.CacheWriteTokens,
					CachedTokens:     tc.first.CachedTokens,
					OutputTokens:     tc.first.OutputTokens,
					USDMicros:        tc.wantMicro,
					Latency:          40 * time.Millisecond,
					Calls:            2,
				}
				if me.Usage != wantUsage {
					t.Fatalf("Usage mismatch:\ngot:  %+v\nwant: %+v", me.Usage, wantUsage)
				}
				entries, err := os.ReadDir(recordDir)
				if err != nil {
					t.Fatalf("ReadDir: %v", err)
				}
				firstKey := ReplayKey("fakeprov", "fake-model-v1", prov.callAt(0).req)
				if len(entries) != 1 || entries[0].Name() != firstKey+".json" {
					t.Fatalf("expected exactly 1 record file (%s.json), got %d files", firstKey, len(entries))
				}
			})
		}
	})

	t.Run("replay_numeric_validation", func(t *testing.T) {
		defer guard(t)
		poison := map[string]Factory{
			"fake": func(_ string, _ ProviderConfig) (Provider, error) {
				t.Fatal("provider factory must never be called in replay mode")
				return nil, nil
			},
		}

		t.Run("largest_representable_charge_succeeds", func(t *testing.T) {
			defer guard(t)
			replayDir := t.TempDir()
			req := simpleRequest()
			writeRawReplayRecord(t, replayDir, "fakeprov", "fake-model-v1", req,
				`{"text":"ok","input_tokens":9223372036854,"cache_write_tokens":0,"cached_tokens":0,"output_tokens":1}`)
			clk := newFakeClock(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
			gw, err := New(singleModelConfig(Prices{Input: maxPrice}), poison, Options{ReplayDir: replayDir, Now: clk.now})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			resp, err := gw.Complete(context.Background(), req)
			if err != nil {
				t.Fatalf("Complete: %v", err)
			}
			wantUsage := Usage{
				Provider:     "fakeprov",
				Model:        "fake-model-v1",
				InputTokens:  9223372036854,
				OutputTokens: 1,
				USDMicros:    9223372036854000000,
				Latency:      0,
				Calls:        1,
			}
			if resp.Text != "ok" || resp.Usage != wantUsage {
				t.Fatalf("unexpected replay response:\ngot:  %+v\nwant: text=ok usage=%+v", resp, wantUsage)
			}
		})

		initialBadCases := []struct {
			name      string
			prices    Prices
			replyJSON string
		}{
			{
				name:      "unrepresentable_charge",
				prices:    Prices{Input: maxPrice},
				replyJSON: `{"text":"ok","input_tokens":9223372036855,"cache_write_tokens":0,"cached_tokens":0,"output_tokens":1}`,
			},
			{
				name:      "token_count_outside_int64",
				prices:    Prices{},
				replyJSON: fmt.Sprintf(`{"text":"ok","input_tokens":%s,"cache_write_tokens":0,"cached_tokens":0,"output_tokens":1}`, overMaxInt64),
			},
			{
				name:      "negative_token_count",
				prices:    Prices{Output: 15000000},
				replyJSON: `{"text":"ok","input_tokens":10,"cache_write_tokens":0,"cached_tokens":0,"output_tokens":-1}`,
			},
		}

		for _, tc := range initialBadCases {
			t.Run("initial_"+tc.name, func(t *testing.T) {
				defer guard(t)
				replayDir := t.TempDir()
				req := simpleRequest()
				writeRawReplayRecord(t, replayDir, "fakeprov", "fake-model-v1", req, tc.replyJSON)
				clk := newFakeClock(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
				gw, err := New(singleModelConfig(tc.prices), poison, Options{ReplayDir: replayDir, Now: clk.now})
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				_, err = gw.Complete(context.Background(), req)
				me := requireErrorCode(t, err, "bad_reply")
				wantUsage := Usage{
					Provider: "fakeprov",
					Model:    "fake-model-v1",
					Latency:  0,
					Calls:    1,
				}
				if me.Usage != wantUsage {
					t.Fatalf("replay bad_reply Usage mismatch:\ngot:  %+v\nwant: %+v", me.Usage, wantUsage)
				}
			})
		}

		repairReplayCases := []struct {
			name            string
			prices          Prices
			firstReply      Reply
			repairReplyJSON string
			wantMicro       int64
		}{
			{
				name:            "repair_token_sum_overflow",
				prices:          Prices{},
				firstReply:      Reply{Text: `{}`, InputTokens: math.MaxInt64, OutputTokens: 1},
				repairReplyJSON: `{"text":"{\"a\":1}","input_tokens":1,"cache_write_tokens":0,"cached_tokens":0,"output_tokens":1}`,
				wantMicro:       0,
			},
			{
				name:            "repair_charge_overflow",
				prices:          Prices{Input: maxPrice},
				firstReply:      Reply{Text: `{}`, InputTokens: 9223372036854, OutputTokens: 1},
				repairReplyJSON: `{"text":"{\"a\":1}","input_tokens":1,"cache_write_tokens":0,"cached_tokens":0,"output_tokens":1}`,
				wantMicro:       9223372036854000000,
			},
			{
				name:            "repair_token_outside_int64",
				prices:          Prices{Input: 3000000, Output: 15000000},
				firstReply:      Reply{Text: `{}`, InputTokens: 1000, OutputTokens: 100},
				repairReplyJSON: fmt.Sprintf(`{"text":"{\"a\":1}","input_tokens":%s,"cache_write_tokens":0,"cached_tokens":0,"output_tokens":1}`, overMaxInt64),
				wantMicro:       4500,
			},
		}

		for _, tc := range repairReplayCases {
			t.Run(tc.name, func(t *testing.T) {
				defer guard(t)
				// Seed the initial and repair replay keys using record mode with a valid repair reply,
				// then replace the repair record with the unrepresentable reply to test replay validation.
				seedDir := t.TempDir()
				seedProv := &fakeProvider{
					steps: []scriptedStep{
						{reply: tc.firstReply},
						{reply: Reply{Text: `{"a":1}`, InputTokens: 0, OutputTokens: 1}},
					},
				}
				recGW, err := New(singleModelConfig(tc.prices), map[string]Factory{
					"fake": func(_ string, _ ProviderConfig) (Provider, error) { return seedProv, nil },
				}, Options{RecordDir: seedDir})
				if err != nil {
					t.Fatalf("New seed gateway: %v", err)
				}
				req := simpleRequest()
				req.Schema = []byte(`{"type":"object","required":["a"]}`)
				if _, err := recGW.Complete(context.Background(), req); err != nil {
					t.Fatalf("seed Complete: %v", err)
				}
				if seedProv.callCount() != 2 {
					t.Fatalf("expected 2 seed calls, got %d", seedProv.callCount())
				}

				writeRawReplayRecord(t, seedDir, "fakeprov", "fake-model-v1", seedProv.callAt(1).req, tc.repairReplyJSON)

				clk := newFakeClock(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC))
				repGW, err := New(singleModelConfig(tc.prices), poison, Options{ReplayDir: seedDir, Now: clk.now})
				if err != nil {
					t.Fatalf("New replay gateway: %v", err)
				}
				_, err = repGW.Complete(context.Background(), req)
				me := requireErrorCode(t, err, "bad_reply")
				wantUsage := Usage{
					Provider:         "fakeprov",
					Model:            "fake-model-v1",
					InputTokens:      tc.firstReply.InputTokens,
					CacheWriteTokens: tc.firstReply.CacheWriteTokens,
					CachedTokens:     tc.firstReply.CachedTokens,
					OutputTokens:     tc.firstReply.OutputTokens,
					USDMicros:        tc.wantMicro,
					Latency:          0,
					Calls:            2,
				}
				if me.Usage != wantUsage {
					t.Fatalf("replay repair bad_reply Usage mismatch:\ngot:  %+v\nwant: %+v", me.Usage, wantUsage)
				}
			})
		}

		t.Run("missing_record_remains_replay_missing", func(t *testing.T) {
			defer guard(t)
			gw, err := New(singleModelConfig(Prices{Input: maxPrice}), poison, Options{ReplayDir: t.TempDir()})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			_, err = gw.Complete(context.Background(), simpleRequest())
			assertErrorCode(t, err, "replay_missing")
		})
	})
}

func TestAC7_MalformedRequests(t *testing.T) {
	defer guard(t)

	prov := &fakeProvider{
		steps: []scriptedStep{
			{reply: Reply{Text: "ok", InputTokens: 10, OutputTokens: 5}},
			{reply: Reply{Text: "ok", InputTokens: 10, OutputTokens: 5}},
		},
	}
	gw, err := New(singleModelConfig(Prices{}), map[string]Factory{
		"fake": func(_ string, _ ProviderConfig) (Provider, error) { return prov, nil },
	}, Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	malformed := []struct {
		name string
		req  Request
	}{
		{
			name: "unknown_role",
			req: Request{
				Role:        "wizard",
				Tier:        "local",
				Messages:    []Message{{Role: "user", Content: "hi"}},
				MaxTokens:   64,
				Temperature: 0,
			},
		},
		{
			name: "empty_role",
			req: Request{
				Role:        "",
				Tier:        "local",
				Messages:    []Message{{Role: "user", Content: "hi"}},
				MaxTokens:   64,
				Temperature: 0,
			},
		},
		{
			name: "empty_tier",
			req: Request{
				Role:        "implementer",
				Tier:        "",
				Messages:    []Message{{Role: "user", Content: "hi"}},
				MaxTokens:   64,
				Temperature: 0,
			},
		},
		{
			name: "nil_messages",
			req: Request{
				Role:        "implementer",
				Tier:        "local",
				Messages:    nil,
				MaxTokens:   64,
				Temperature: 0,
			},
		},
		{
			name: "empty_messages",
			req: Request{
				Role:        "implementer",
				Tier:        "local",
				Messages:    []Message{},
				MaxTokens:   64,
				Temperature: 0,
			},
		},
		{
			name: "last_message_assistant",
			req: Request{
				Role: "implementer",
				Tier: "local",
				Messages: []Message{
					{Role: "user", Content: "hi"},
					{Role: "assistant", Content: "hello"},
				},
				MaxTokens:   64,
				Temperature: 0,
			},
		},
		{
			name: "only_assistant_message",
			req: Request{
				Role:        "implementer",
				Tier:        "local",
				Messages:    []Message{{Role: "assistant", Content: "hello"}},
				MaxTokens:   64,
				Temperature: 0,
			},
		},
		{
			name: "invalid_message_role_system",
			req: Request{
				Role: "implementer",
				Tier: "local",
				Messages: []Message{
					{Role: "system", Content: "nope"},
					{Role: "user", Content: "hi"},
				},
				MaxTokens:   64,
				Temperature: 0,
			},
		},
		{
			name: "empty_message_role",
			req: Request{
				Role: "implementer",
				Tier: "local",
				Messages: []Message{
					{Role: "", Content: "nope"},
					{Role: "user", Content: "hi"},
				},
				MaxTokens:   64,
				Temperature: 0,
			},
		},
		{
			name: "max_tokens_zero",
			req: Request{
				Role:        "implementer",
				Tier:        "local",
				Messages:    []Message{{Role: "user", Content: "hi"}},
				MaxTokens:   0,
				Temperature: 0,
			},
		},
		{
			name: "max_tokens_negative",
			req: Request{
				Role:        "implementer",
				Tier:        "local",
				Messages:    []Message{{Role: "user", Content: "hi"}},
				MaxTokens:   -1,
				Temperature: 0,
			},
		},
		{
			name: "temperature_negative",
			req: Request{
				Role:        "implementer",
				Tier:        "local",
				Messages:    []Message{{Role: "user", Content: "hi"}},
				MaxTokens:   64,
				Temperature: -0.1,
			},
		},
		{
			name: "temperature_3",
			req: Request{
				Role:        "implementer",
				Tier:        "local",
				Messages:    []Message{{Role: "user", Content: "hi"}},
				MaxTokens:   64,
				Temperature: 3,
			},
		},
		{
			name: "temperature_above_2",
			req: Request{
				Role:        "implementer",
				Tier:        "local",
				Messages:    []Message{{Role: "user", Content: "hi"}},
				MaxTokens:   64,
				Temperature: 2.01,
			},
		},
		{
			name: "temperature_nan",
			req: Request{
				Role:        "implementer",
				Tier:        "local",
				Messages:    []Message{{Role: "user", Content: "hi"}},
				MaxTokens:   64,
				Temperature: math.NaN(),
			},
		},
		{
			name: "temperature_pos_inf",
			req: Request{
				Role:        "implementer",
				Tier:        "local",
				Messages:    []Message{{Role: "user", Content: "hi"}},
				MaxTokens:   64,
				Temperature: math.Inf(1),
			},
		},
		{
			name: "temperature_neg_inf",
			req: Request{
				Role:        "implementer",
				Tier:        "local",
				Messages:    []Message{{Role: "user", Content: "hi"}},
				MaxTokens:   64,
				Temperature: math.Inf(-1),
			},
		},
		{
			name: "schema_invalid_json",
			req: Request{
				Role:        "implementer",
				Tier:        "local",
				Messages:    []Message{{Role: "user", Content: "hi"}},
				Schema:      []byte(`{not json`),
				MaxTokens:   64,
				Temperature: 0,
			},
		},
		{
			name: "schema_does_not_compile",
			req: Request{
				Role:        "implementer",
				Tier:        "local",
				Messages:    []Message{{Role: "user", Content: "hi"}},
				Schema:      []byte(`{"type": 123}`),
				MaxTokens:   64,
				Temperature: 0,
			},
		},
		{
			name: "schema_non_object_array",
			req: Request{
				Role:        "implementer",
				Tier:        "local",
				Messages:    []Message{{Role: "user", Content: "hi"}},
				Schema:      []byte(`{"type": "array"}`),
				MaxTokens:   64,
				Temperature: 0,
			},
		},
		{
			name: "schema_non_object_string",
			req: Request{
				Role:        "implementer",
				Tier:        "local",
				Messages:    []Message{{Role: "user", Content: "hi"}},
				Schema:      []byte(`{"type": "string"}`),
				MaxTokens:   64,
				Temperature: 0,
			},
		},
		{
			name: "malformed_takes_precedence_over_unmapped_tier",
			req: Request{
				Role:        "implementer",
				Tier:        "unmapped_tier",
				Messages:    []Message{{Role: "user", Content: "hi"}},
				MaxTokens:   0,
				Temperature: 0,
			},
		},
	}

	for _, tc := range malformed {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			_, err := gw.Complete(context.Background(), tc.req)
			assertErrorCode(t, err, "bad_request")
			if prov.callCount() != 0 {
				t.Fatalf("expected 0 provider calls on bad_request, got %d", prov.callCount())
			}
		})
	}

	// Boundary valid temperatures 0 and 2 must be accepted.
	for _, tc := range []struct {
		name string
		temp float64
	}{
		{"valid_boundary_temperature_0", 0},
		{"valid_boundary_temperature_2", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			req := simpleRequest()
			req.Temperature = tc.temp
			resp, err := gw.Complete(context.Background(), req)
			if err != nil {
				t.Fatalf("Complete with temperature=%v: %v", tc.temp, err)
			}
			if resp.Text != "ok" {
				t.Fatalf("got Text=%q, want ok", resp.Text)
			}
		})
	}
}
