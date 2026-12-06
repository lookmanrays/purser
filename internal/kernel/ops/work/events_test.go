package work

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/testvectors"
)

func guard(t *testing.T) {
	if r := recover(); r != nil {
		t.Fatalf("panic: %v", r)
	}
}

var workEventTypes = []string{
	"WorkCreated",
	"CoverageSet",
	"WorkAssigned",
	"ResultSubmitted",
	"ObligationSet",
	"RunOpened",
	"ObservationRecorded",
	"EvidenceRecorded",
	"ObligationWaived",
	"WorkAccepted",
	"WorkClosed",
	"WorkReopened",
	"CommitmentSatisfied",
	"CommitmentReopened",
}

// AC-1: Folding each golden log from tests/test_work.py through the M1 and
// work reducers reproduces every recorded snapshot.
func TestAC1_GoldenWorkReplay(t *testing.T) {
	defer guard(t)

	t.Run("AllWorkEventsRegistered", func(t *testing.T) {
		defer guard(t)

		reg := projection.Base()
		if err := RegisterEvents(reg); err != nil {
			t.Fatalf("RegisterEvents: %v", err)
		}
		for _, ev := range workEventTypes {
			if !reg.Known(ev, 1) {
				t.Errorf("registry missing (%s, v1)", ev)
			}
		}
	})

	t.Run("GoldenTestWorkScenarios", func(t *testing.T) {
		defer guard(t)

		var workNames []string
		for _, name := range testvectors.GoldenNames() {
			if strings.HasPrefix(name, "test_work.") {
				workNames = append(workNames, name)
			}
		}
		if len(workNames) != 8 {
			t.Fatalf("found %d test_work golden scenarios, want 8: %v", len(workNames), workNames)
		}

		for _, name := range workNames {
			t.Run(name, func(t *testing.T) {
				defer guard(t)

				reg := projection.Base()
				if err := RegisterEvents(reg); err != nil {
					t.Fatalf("RegisterEvents: %v", err)
				}
				sc := testvectors.Golden(name)

				proj := projection.Empty()
				snapIdx := 0
				for _, gev := range sc.Events {
					ev := codec.Event{
						V:            gev.V,
						EventVersion: gev.EventVersion,
						Revision:     gev.Revision,
						BatchStart:   gev.BatchStart,
						BatchSize:    gev.BatchSize,
						ActorID:      gev.ActorID,
						ProposalID:   gev.ProposalID,
						At:           gev.At,
						Type:         gev.Type,
						Data:         gev.Data,
						PrevHash:     gev.PrevHash,
						Hash:         gev.Hash,
					}
					next, _, err := reg.Apply(proj, ev)
					if err != nil {
						t.Fatalf("Apply rev %d (%s): %v", gev.Revision, gev.Type, err)
					}
					proj = next

					if gev.Revision == gev.BatchStart+gev.BatchSize-1 {
						if snapIdx >= len(sc.Snapshots) {
							t.Fatalf("more batches than snapshots at rev %d", gev.Revision)
						}
						wantSnap := sc.Snapshots[snapIdx]
						snapIdx++
						if wantSnap.Revision != gev.Revision {
							t.Fatalf("snapshot revision = %d, want %d", wantSnap.Revision, gev.Revision)
						}
						gotSum, err := proj.Checksum()
						if err != nil {
							t.Fatalf("proj.Checksum rev %d: %v", gev.Revision, err)
						}
						if gotSum != wantSnap.ProjectionChecksum {
							t.Errorf("rev %d checksum = %s, want %s", gev.Revision, gotSum, wantSnap.ProjectionChecksum)
						}
						if !reflect.DeepEqual(proj.Map(), wantSnap.Projection) {
							t.Errorf("rev %d projection mismatch:\ngot  %v\nwant %v", gev.Revision, proj.Map(), wantSnap.Projection)
						}
					}
				}
				if snapIdx != len(sc.Snapshots) {
					t.Errorf("checked %d snapshots, want %d", snapIdx, len(sc.Snapshots))
				}
			})
		}
	})
}

// AC-2: Each malformed event in the fixture fails with integrity_error at its revision.
func TestAC2_MalformedWorkEvents(t *testing.T) {
	defer guard(t)

	raw, err := os.ReadFile(filepath.Join("testdata", "events", "malformed.json"))
	if err != nil {
		t.Fatalf("read malformed.json: %v", err)
	}
	doc, err := codec.DecodeObject(raw)
	if err != nil {
		t.Fatalf("codec.DecodeObject malformed.json: %v", err)
	}
	baseMap, ok := doc["base_projection"].(map[string]any)
	if !ok {
		t.Fatal("malformed.json missing base_projection object")
	}
	baseProj, err := projection.FromMap(baseMap)
	if err != nil {
		t.Fatalf("projection.FromMap: %v", err)
	}
	rawCases, ok := doc["cases"].([]any)
	if !ok || len(rawCases) != len(workEventTypes) {
		t.Fatalf("got %d cases, want %d (one per work event type)", len(rawCases), len(workEventTypes))
	}

	reg := projection.Base()
	if err := RegisterEvents(reg); err != nil {
		t.Fatalf("RegisterEvents: %v", err)
	}

	seenTypes := make(map[string]bool, len(workEventTypes))
	for _, item := range rawCases {
		tc, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("case entry is not an object: %T", item)
		}
		name := tc["name"].(string)
		etype := tc["type"].(string)
		rev := tc["revision"].(int64)
		data := tc["data"].(map[string]any)
		wantErr := tc["expected_error"].(string)
		seenTypes[etype] = true

		t.Run(name, func(t *testing.T) {
			defer guard(t)

			next, _, err := reg.Apply(baseProj, codec.Event{
				V:            1,
				EventVersion: 1,
				Revision:     rev,
				BatchStart:   rev,
				BatchSize:    1,
				Type:         etype,
				Data:         data,
			})
			if err == nil {
				t.Fatalf("Apply(%s) succeeded, want %s at revision %d", name, wantErr, rev)
			}
			var ce *codec.Error
			if !errors.As(err, &ce) {
				t.Fatalf("Apply(%s) error = %T (%v), want *codec.Error", name, err, err)
			}
			if ce.Code != wantErr {
				t.Errorf("Apply(%s) code = %q, want %q", name, ce.Code, wantErr)
			}
			if ce.Revision != rev {
				t.Errorf("Apply(%s) revision = %d, want %d", name, ce.Revision, rev)
			}
			if !reflect.DeepEqual(next.Map(), baseProj.Map()) {
				t.Errorf("Apply(%s) mutated projection on error", name)
			}
		})
	}

	for _, etype := range workEventTypes {
		if !seenTypes[etype] {
			t.Errorf("fixture missing malformed case for %s", etype)
		}
	}
}
