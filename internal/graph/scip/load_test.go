package scip_test

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/lookmanrays/purser/internal/graph/scip"
	"github.com/lookmanrays/purser/internal/graph/store"
)

type goldenGraph struct {
	Indexer store.Indexer `json:"indexer"`
	Files   []string      `json:"files"`
	Nodes   []store.Node  `json:"nodes"`
	Edges   []store.Edge  `json:"edges"`
}

func TestAC1_GoGolden(t *testing.T) {
	defer guard(t)
	assertGolden(t, "go")
}

func TestAC1_LoadDocumentFilter(t *testing.T) {
	defer guard(t)

	for _, tc := range []struct {
		name  string
		only  map[string]bool
		files []string
	}{
		{
			name:  "one document",
			only:  map[string]bool{"counter.go": false, "counter_test.go": true},
			files: []string{"file:counter_test.go"},
		},
		{name: "empty selection", only: map[string]bool{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			batches, _, err := loadFixture("go", tc.only)
			if err != nil {
				t.Fatal(err)
			}
			if got := batchFiles(t, batches); !slices.Equal(got, tc.files) {
				t.Fatalf("batch files = %v, want %v", got, tc.files)
			}
		})
	}
}

func TestAC2_TypeScriptGolden(t *testing.T) {
	defer guard(t)
	assertGolden(t, "ts")
}

func TestAC2_RangeAndSignaturePrecedence(t *testing.T) {
	defer guard(t)
	assertGolden(t, "parity")
}

func TestAC2_InvalidIndex(t *testing.T) {
	defer guard(t)

	t.Run("truncated protobuf", func(t *testing.T) {
		defer guard(t)
		indexPath := filepath.Join(t.TempDir(), "index.scip")
		// Metadata claims two bytes of payload, and only one follows.
		writeFile(t, indexPath, []byte{0x0a, 0x02, 0xff}, 0o600)
		_, _, err := scip.Load(indexPath, filepath.Join("testdata", "ts"), nil)
		requireError(t, err, "invalid_index")
	})

	t.Run("range outside file", func(t *testing.T) {
		defer guard(t)
		repo := t.TempDir()
		writeFile(t, filepath.Join(repo, "probe.ts"), []byte("x\n"), 0o600)
		_, _, err := scip.Load(filepath.Join("testdata", "parity", "index.scip"), repo, nil)
		requireError(t, err, "invalid_index")
	})
}

func TestAC3_ImplementsInterface(t *testing.T) {
	defer guard(t)
	golden := readGolden(t, "go")
	var want store.Edge
	for _, edge := range golden.Edges {
		if edge.Kind == store.EdgeImplements && strings.HasSuffix(edge.From, "/Counter#") {
			want = edge
			break
		}
	}
	if want.To == "" {
		t.Fatal("Go golden lacks the Counter to Reader implements edge")
	}
	batches, _, err := loadFixture("go", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, batch := range batches {
		if slices.Contains(batch.Edges, want) {
			return
		}
	}
	t.Fatalf("missing implements edge %+v", want)
}

func TestAC4_LocalSymbolsAreSkipped(t *testing.T) {
	defer guard(t)
	for _, fixture := range []string{"go", "ts"} {
		t.Run(fixture, func(t *testing.T) {
			defer guard(t)
			batches, _, err := loadFixture(fixture, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(batches) == 0 {
				t.Fatal("got no batches")
			}
			for _, batch := range batches {
				for _, node := range batch.Nodes {
					if strings.HasPrefix(node.ID, "sym:local ") || strings.HasPrefix(node.ID, "local ") {
						t.Errorf("local symbol emitted as a node: %+v", node)
					}
				}
			}
		})
	}
}

func assertGolden(t *testing.T, fixture string) {
	t.Helper()
	want := readGolden(t, fixture)
	batches, indexer, err := loadFixture(fixture, nil)
	if err != nil {
		t.Fatal(err)
	}
	if indexer != want.Indexer {
		t.Errorf("indexer = %+v, want %+v", indexer, want.Indexer)
	}
	if got := batchFiles(t, batches); !slices.Equal(got, want.Files) {
		t.Errorf("batch files = %v, want %v", got, want.Files)
	}

	gotNodes := make(map[string]store.Node)
	gotEdges := make(map[edgeKey]store.Edge)
	for _, batch := range batches {
		seenNodes := make(map[string]bool)
		for _, node := range batch.Nodes {
			if seenNodes[node.ID] {
				t.Errorf("duplicate node %q in batch for %v", node.ID, batch.Files)
			}
			seenNodes[node.ID] = true
			if prior, ok := gotNodes[node.ID]; ok && !reflect.DeepEqual(prior, node) {
				t.Errorf("conflicting entries for node %q", node.ID)
			}
			if node.Owner != "" && !slices.Contains(batch.Files, node.Owner) {
				t.Errorf("node %q with owner %q is in batch for %v", node.ID, node.Owner, batch.Files)
			}
			gotNodes[node.ID] = node
		}
		seenEdges := make(map[edgeKey]bool)
		for _, edge := range batch.Edges {
			key := keyOf(edge)
			if seenEdges[key] {
				t.Errorf("duplicate edge %+v in batch for %v", key, batch.Files)
			}
			seenEdges[key] = true
			if prior, ok := gotEdges[key]; ok && prior != edge {
				t.Errorf("conflicting entries for edge %+v", key)
			}
			gotEdges[key] = edge
		}
	}

	wantNodes := make(map[string]store.Node, len(want.Nodes))
	for _, node := range want.Nodes {
		wantNodes[node.ID] = node
	}
	wantEdges := make(map[edgeKey]store.Edge, len(want.Edges))
	for _, edge := range want.Edges {
		wantEdges[keyOf(edge)] = edge
	}

	assertSet(t, "node", gotNodes, wantNodes)
	assertSet(t, "edge", gotEdges, wantEdges)
}

type edgeKey struct {
	from, to string
	kind     store.EdgeKind
}

func keyOf(edge store.Edge) edgeKey {
	return edgeKey{from: edge.From, to: edge.To, kind: edge.Kind}
}

func assertSet[K comparable, V any](t *testing.T, label string, got, want map[K]V) {
	t.Helper()
	for key, expected := range want {
		actual, ok := got[key]
		if !ok {
			t.Errorf("missing %s %v", label, key)
		} else if !reflect.DeepEqual(actual, expected) {
			t.Errorf("%s %v = %s, want %s", label, key, graphJSON(t, actual), graphJSON(t, expected))
		}
	}
	for key := range got {
		if _, ok := want[key]; !ok {
			t.Errorf("unexpected %s %v", label, key)
		}
	}
}

func graphJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func batchFiles(t *testing.T, batches []store.Batch) []string {
	t.Helper()
	files := make([]string, 0, len(batches))
	for _, batch := range batches {
		if len(batch.Files) != 1 {
			t.Fatalf("batch must identify one document, got %v", batch.Files)
		}
		files = append(files, batch.Files[0])
	}
	slices.Sort(files)
	return files
}

func readGolden(t *testing.T, fixture string) goldenGraph {
	t.Helper()
	path := filepath.Join("testdata", fixture, "golden.json")
	data := readFile(t, path)
	var golden goldenGraph
	if err := json.Unmarshal(data, &golden); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return golden
}

func loadFixture(fixture string, only map[string]bool) ([]store.Batch, store.Indexer, error) {
	repo := filepath.Join("testdata", fixture)
	return scip.Load(filepath.Join(repo, "index.scip"), repo, only)
}

func guard(t *testing.T) {
	t.Helper()
	if value := recover(); value != nil {
		t.Fatalf("panic: %v", value)
	}
}
