package decision_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
	"github.com/lookmanrays/purser/internal/kernel/ops/decision"
	"github.com/lookmanrays/purser/internal/kernel/ops/work"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/testvectors"
)

func TestAC7_GoldenDecisionSnapshots(t *testing.T) {
	defer guard(t)

	reg := decisionRegistry(t)
	for _, name := range []string{
		"AssumptionCreated", "DecisionRecorded", "DecisionOpinionRecorded",
		"PremiseObserved", "DependencyAdded", "DependencyRemoved",
	} {
		if !reg.Known(name, 1) {
			t.Errorf("missing reducer for %s v1", name)
		}
	}
	count := 0
	for _, name := range testvectors.GoldenNames() {
		if !strings.HasPrefix(name, "test_decisions.") {
			continue
		}
		count++
		t.Run(name, func(t *testing.T) {
			defer guard(t)
			scenario := testvectors.Golden(name)
			events := goldenEvents(t, scenario)
			p := projection.Empty()
			snapshotIndex := 0
			for _, event := range events {
				p = foldEvent(t, reg, p, event)
				if event.Revision != event.BatchStart+event.BatchSize-1 {
					continue
				}
				if snapshotIndex >= len(scenario.Snapshots) {
					t.Fatalf("unexpected batch ending at revision %d", event.Revision)
				}
				want := scenario.Snapshots[snapshotIndex]
				snapshotIndex++
				if event.Revision != want.Revision || event.Hash != want.HeadHash {
					t.Fatalf("snapshot %d head = (%d, %s), want (%d, %s)",
						snapshotIndex, event.Revision, event.Hash, want.Revision, want.HeadHash)
				}
				checksum, err := p.Checksum()
				if err != nil || checksum != want.ProjectionChecksum {
					t.Errorf("revision %d checksum = %s, %v, want %s",
						event.Revision, checksum, err, want.ProjectionChecksum)
				}
				assertEqual(t, fmt.Sprintf("projection at revision %d", event.Revision), p.Map(), want.Projection)
			}
			if snapshotIndex != len(scenario.Snapshots) {
				t.Fatalf("checked %d snapshots, want %d", snapshotIndex, len(scenario.Snapshots))
			}
		})
	}
	if count != 7 {
		t.Fatalf("found %d decision golden logs, want 7", count)
	}
}

func TestAC7_ReferenceReducerRejections(t *testing.T) {
	defer guard(t)

	reg := decisionRegistry(t)
	rawCases, ok := fixture(t)["reducer_probes"].([]any)
	if !ok || len(rawCases) == 0 {
		t.Fatal("missing reducer parity probes")
	}
	casesByScenario := make(map[string]map[int64][]map[string]any)
	for _, raw := range rawCases {
		probe := raw.(map[string]any)
		scenario := probe["scenario"].(string)
		revision := probe["revision"].(int64)
		if casesByScenario[scenario] == nil {
			casesByScenario[scenario] = make(map[int64][]map[string]any)
		}
		byRevision := casesByScenario[scenario]
		byRevision[revision] = append(byRevision[revision], probe)
	}
	executed := 0
	for scenario, cases := range casesByScenario {
		p := projection.Empty()
		for _, event := range goldenEvents(t, testvectors.Golden(scenario)) {
			for i, probe := range cases[event.Revision] {
				executed++
				t.Run(fmt.Sprintf("%s/%d_%d_%s", scenario, event.Revision, i, probe["label"]), func(t *testing.T) {
					defer guard(t)
					rejectProbe(t, reg, p, event, probe)
				})
			}
			p = foldEvent(t, reg, p, event)
		}
	}
	if executed != len(rawCases) {
		t.Fatalf("executed %d of %d reducer probes", executed, len(rawCases))
	}
}

func decisionRegistry(t *testing.T) *projection.Registry {
	t.Helper()
	reg := projection.Base()
	g := gate.New(gate.Options{})
	if err := work.RegisterEvents(reg); err != nil {
		t.Fatal(err)
	}
	if err := decision.Register(g, reg); err != nil {
		t.Fatal(err)
	}
	return reg
}

func goldenEvents(t *testing.T, scenario *testvectors.GoldenScenario) []codec.Event {
	t.Helper()
	events := make([]codec.Event, 0, len(scenario.Events))
	for _, event := range scenario.Events {
		events = append(events, codec.Event(event))
	}
	if err := codec.VerifyChain(events, codec.ZeroHash, 1); err != nil {
		t.Fatal(err)
	}
	return events
}

func foldEvent(t *testing.T, reg *projection.Registry, p projection.Projection, event codec.Event) projection.Projection {
	t.Helper()
	next, _, err := reg.Apply(p, event)
	if err != nil {
		t.Fatalf("apply %s at revision %d: %v", event.Type, event.Revision, err)
	}
	return next
}

func rejectProbe(t *testing.T, reg *projection.Registry, p projection.Projection, event codec.Event, probe map[string]any) {
	t.Helper()
	event.Type = probe["type"].(string)
	event.Data = probe["data"].(map[string]any)
	event.BatchStart = event.Revision
	event.BatchSize = 1
	var err error
	event.Hash, err = event.ComputeHash()
	if err != nil {
		t.Fatal(err)
	}
	if err := codec.VerifyChain([]codec.Event{event}, event.PrevHash, event.Revision); err != nil {
		t.Fatalf("invalid probe envelope: %v", err)
	}
	before, err := p.Checksum()
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = reg.Apply(p, event)
	var coded *codec.Error
	if !errors.As(err, &coded) || coded.Code != probe["code"] || coded.Revision != probe["error_revision"] {
		t.Fatalf("apply %s at revision %d = %v, want %s at revision %d",
			event.Type, event.Revision, err, probe["code"], probe["error_revision"])
	}
	after, err := p.Checksum()
	if err != nil || before != after {
		t.Fatalf("rejected reducer changed its input: checksum before %s, after %s, error %v", before, after, err)
	}
}
