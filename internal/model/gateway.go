package model

import (
	"cmp"
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"time"
)

type route struct {
	role Role
	tier Tier
}

// Gateway routes completions to configured providers or recorded replies.
type Gateway struct {
	routes    map[route]Spec
	providers map[string]Provider
	opts      Options
}

// New builds a gateway. In replay mode it builds no provider at all.
func New(cfg Config, factories map[string]Factory, opts Options) (*Gateway, error) {
	if opts.RecordDir != "" && opts.ReplayDir != "" {
		return nil, configError("RecordDir and ReplayDir are mutually exclusive")
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Jitter == nil {
		opts.Jitter = rand.Float64
	}
	if opts.Sleep == nil {
		opts.Sleep = sleepContext
	}
	g := &Gateway{routes: make(map[route]Spec), providers: make(map[string]Provider), opts: opts}
	if opts.ReplayDir == "" {
		for name, provider := range cfg.Providers {
			factory := factories[provider.Kind]
			if factory == nil {
				return nil, configError("providers." + name + ".kind: no factory for " + provider.Kind)
			}
			p, err := factory(name, provider)
			if err != nil {
				return nil, fmt.Errorf("%w: %w", configError("providers."+name), err)
			}
			if p == nil {
				return nil, configError("providers." + name + ": factory returned no provider")
			}
			g.providers[name] = p
		}
	}
	for role, tiers := range cfg.Roles {
		for tier, model := range tiers {
			g.routes[route{role: role, tier: tier}] = cfg.Models[model]
		}
	}
	return g, nil
}

// NewFromEnv is New with LoadConfig(path) and the two environment variables.
func NewFromEnv(path string, factories map[string]Factory) (*Gateway, error) {
	cfg, err := LoadConfig(path)
	if err != nil {
		return nil, err
	}
	return New(cfg, factories, Options{
		RecordDir: os.Getenv("PURSER_MODEL_RECORD"),
		ReplayDir: os.Getenv("PURSER_MODEL_REPLAY"),
	})
}

// Models lists every configured role and tier, sorted by role then tier.
func (g *Gateway) Models(ctx context.Context) []Info {
	health := make(map[string]bool, len(g.providers))
	for name, p := range g.providers {
		health[name] = p.Health(ctx) == nil
	}
	out := make([]Info, 0, len(g.routes))
	for key, spec := range g.routes {
		out = append(out, Info{
			Role: key.role, Tier: key.tier, Provider: spec.Provider, Model: spec.Name,
			Healthy: g.opts.ReplayDir != "" || health[spec.Provider],
		})
	}
	slices.SortFunc(out, func(a, b Info) int {
		return cmp.Or(cmp.Compare(a.Role, b.Role), cmp.Compare(a.Tier, b.Tier))
	})
	return out
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
