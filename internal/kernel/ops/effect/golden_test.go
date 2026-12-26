package effect_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/ops/decision"
	"github.com/lookmanrays/purser/internal/kernel/ops/effect"
	"github.com/lookmanrays/purser/internal/kernel/ops/work"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/testvectors"
)

func TestAC8_GoldenEffectSnapshots(t *testing.T) {
	defer guard(t)

	count := 0
	for _, name := range testvectors.GoldenNames() {
		if !strings.HasPrefix(name, "test_effects.") {
			continue
		}
		count++
		t.Run(name, func(t *testing.T) {
			defer guard(t)

			reg := projection.Base()
			g := gate.New(gate.Options{})
			if err := work.Register(g, reg); err != nil {
				t.Fatal(err)
			}
			if err := decision.Register(g, reg); err != nil {
				t.Fatal(err)
			}
			if err := effect.Register(g, reg); err != nil {
				t.Fatal(err)
			}
			foldEffectGolden(t, reg, testvectors.Golden(name))
		})
	}
	if count != 8 {
		t.Fatalf("found %d effect golden logs, want 8", count)
	}
}

func foldEffectGolden(t *testing.T, reg *projection.Registry, scenario *testvectors.GoldenScenario) {
	t.Helper()

	events := make([]codec.Event, 0, len(scenario.Events))
	for _, event := range scenario.Events {
		events = append(events, codec.Event(event))
	}
	if err := codec.VerifyChain(events, codec.ZeroHash, 1); err != nil {
		t.Fatal(err)
	}
	p := projection.Empty()
	index := 0
	for _, event := range events {
		next, _, err := reg.Apply(p, event)
		if err != nil {
			t.Fatalf("apply %s at revision %d: %v", event.Type, event.Revision, err)
		}
		p = next
		if event.Revision != event.BatchStart+event.BatchSize-1 {
			continue
		}
		if index >= len(scenario.Snapshots) {
			t.Fatalf("extra batch ending at revision %d", event.Revision)
		}
		want := scenario.Snapshots[index]
		index++
		if event.Revision != want.Revision || event.Hash != want.HeadHash {
			t.Fatalf("snapshot %d head = (%d, %s), want (%d, %s)",
				index, event.Revision, event.Hash, want.Revision, want.HeadHash)
		}
		sum, err := p.Checksum()
		if err != nil || sum != want.ProjectionChecksum {
			t.Errorf("revision %d checksum = %s, %v, want %s", event.Revision, sum, err, want.ProjectionChecksum)
		}
		assertEffectObject(t, fmt.Sprintf("projection at revision %d", event.Revision), p.Map(), want.Projection)
	}
	if index != len(scenario.Snapshots) {
		t.Fatalf("checked %d snapshots, want %d", index, len(scenario.Snapshots))
	}
}
