// Package model provides the model gateway interface, configuration loading,
// structured output validation, retries, usage pricing, and record/replay.
package model

import (
	"context"
	"time"
)

var unimplemented = func() { panic("unimplemented: P3-01") }

// Role identifies a Purser role (router, architect, lead, test_author,
// implementer, integrator, reviewer).
type Role string

// Tier identifies a configured model tier from config/models.yaml.
type Tier string

// Message is one conversation turn with role user or assistant.
type Message struct {
	Role    string
	Content string
}

// Request is a model completion request routed by role and tier.
type Request struct {
	Role         Role
	Tier         Tier
	StablePrefix string
	System       string
	Messages     []Message
	Schema       []byte
	MaxTokens    int
	Temperature  float64
	WorkID       string
}

// Reply is one provider call's result. InputTokens excludes cache reads and writes.
type Reply struct {
	Text             string
	InputTokens      int64
	CacheWriteTokens int64
	CachedTokens     int64
	OutputTokens     int64
}

// Usage records provider, model, token counts, cost, latency, and call count.
type Usage struct {
	Provider         string
	Model            string
	InputTokens      int64
	CacheWriteTokens int64
	CachedTokens     int64
	OutputTokens     int64
	USDMicros        int64
	Latency          time.Duration
	Calls            int
}

// Response is the result of Gateway.Complete.
type Response struct {
	Text  string
	JSON  map[string]any
	Usage Usage
}

// Provider is one configured endpoint. It returns *Error with code
// throttled or provider_unavailable for failures worth retrying.
type Provider interface {
	Complete(ctx context.Context, model string, r Request) (Reply, error)
	Health(ctx context.Context) error
}

// Factory builds a provider of one kind from its config entry.
type Factory func(name string, p ProviderConfig) (Provider, error)

// Error is a structured gateway or provider error.
type Error struct {
	Code   string
	Detail string
	Usage  Usage
}

// Error formats e as an error message.
func (*Error) Error() string { unimplemented(); return "" }

// ProviderConfig describes a configured provider endpoint.
type ProviderConfig struct {
	Kind      string
	BaseURL   string
	APIKeyEnv string
	Region    string
	Profile   string
}

// Prices holds per-million-token prices in USD micros.
type Prices struct{ Input, CacheWrite, Cached, Output int64 }

// Spec is one model entry in Config.Models.
type Spec struct {
	Provider string
	Name     string
	Prices   Prices
}

// Config holds parsed providers, models, and role-to-tier mappings.
type Config struct {
	Providers map[string]ProviderConfig
	Models    map[string]Spec
	Roles     map[Role]map[Tier]string
}

// LoadConfig reads config/models.yaml.
func LoadConfig(_ string) (Config, error) { unimplemented(); return Config{}, nil }

// Options configures recording, replay, and injected timing hooks.
type Options struct {
	RecordDir string
	ReplayDir string
	Sleep     func(ctx context.Context, d time.Duration) error
	Jitter    func() float64
	Now       func() time.Time
}

// Gateway routes model requests, handles retries and structured output, and meters usage.
type Gateway struct{}

// New builds a gateway. In replay mode it builds no provider at all.
func New(_ Config, _ map[string]Factory, _ Options) (*Gateway, error) {
	unimplemented()
	return nil, nil
}

// NewFromEnv is New with LoadConfig(path) and the two environment variables.
func NewFromEnv(_ string, _ map[string]Factory) (*Gateway, error) {
	unimplemented()
	return nil, nil
}

// Complete executes a completion request against the configured model.
func (*Gateway) Complete(_ context.Context, _ Request) (Response, error) {
	unimplemented()
	return Response{}, nil
}

// Info describes one configured role and tier.
type Info struct {
	Role     Role
	Tier     Tier
	Provider string
	Model    string
	Healthy  bool
}

// Models lists every configured role and tier, sorted by role then tier.
func (*Gateway) Models(_ context.Context) []Info { unimplemented(); return nil }

// ReplayKey is the record file name, without .json, for one provider call.
func ReplayKey(_, _ string, _ Request) string { unimplemented(); return "" }
