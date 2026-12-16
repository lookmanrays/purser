// Package model configures and exposes Purser's model gateway.
package model

import (
	"context"
	"time"
)

var unimplemented = func() { panic("unimplemented: P3-01c") }

// Role identifies a model consumer.
type Role string

// Tier is a configured tier name for a role.
type Tier string

// Message is one user or assistant message.
type Message struct {
	Role    string
	Content string
}

// Request is a model completion request.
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

// Reply is one provider call's result. Token counts are nonnegative.
// InputTokens excludes cache reads and writes.
type Reply struct {
	Text             string
	InputTokens      int64
	CacheWriteTokens int64
	CachedTokens     int64
	OutputTokens     int64
}

// Usage accounts for the provider calls made for a completion.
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

// Response is a gateway completion result.
type Response struct {
	Text  string
	JSON  map[string]any
	Usage Usage
}

// Provider is one configured endpoint.
type Provider interface {
	Complete(ctx context.Context, model string, r Request) (Reply, error)
	Health(ctx context.Context) error
}

// Factory builds a provider of one kind from its config entry.
type Factory func(name string, p ProviderConfig) (Provider, error)

// Error reports a gateway or provider failure.
type Error struct {
	Code   string
	Detail string
	Usage  Usage
}

// Error returns a description of the failure.
func (*Error) Error() string { unimplemented(); return "" }

// ProviderConfig describes a configured provider endpoint.
type ProviderConfig struct {
	Kind      string
	BaseURL   string
	APIKeyEnv string
	Region    string
	Profile   string
}

// Prices gives token prices in USD micros per million tokens.
type Prices struct{ Input, CacheWrite, Cached, Output int64 }

// Spec is one model entry in Config.Models.
type Spec struct {
	Provider string
	Name     string
	Prices   Prices
}

// Config maps roles and tiers to models and their providers.
type Config struct {
	Providers map[string]ProviderConfig
	Models    map[string]Spec
	Roles     map[Role]map[Tier]string
}

// LoadConfig reads config/models.yaml.
func LoadConfig(_ string) (Config, error) { unimplemented(); return Config{}, nil }

// Options controls transport mode and timing.
type Options struct {
	RecordDir string
	ReplayDir string
	Sleep     func(ctx context.Context, d time.Duration) error
	Jitter    func() float64
	Now       func() time.Time
}

// Gateway holds the configured model routes.
type Gateway struct{}

// New builds a gateway. In replay mode it builds no provider at all.
func New(_ Config, _ map[string]Factory, _ Options) (*Gateway, error) {
	unimplemented()
	return nil, nil
}

// NewFromEnv is New with LoadConfig(path) and the two mode environment variables.
func NewFromEnv(_ string, _ map[string]Factory) (*Gateway, error) { unimplemented(); return nil, nil }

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
