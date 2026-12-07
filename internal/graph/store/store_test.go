package store_test

import (
	"cmp"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/graph/store"
	_ "modernc.org/sqlite"
)

type graphFixture struct {
	Batch  store.Batch
	Meta   store.Meta
	Digest string
}

func guard(t *testing.T) {
	if r := recover(); r != nil {
		t.Fatalf("panic: %v", r)
	}
}

func loadFixture(t *testing.T) graphFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/graph.json")
	if err != nil {
		t.Fatal(err)
	}
	var f graphFixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f graphFixture) nodeIndex(t *testing.T, name string) int {
	t.Helper()
	i := slices.IndexFunc(f.Batch.Nodes, func(n store.Node) bool { return n.Name == name })
	if i < 0 {
		t.Fatalf("fixture has no node named %q", name)
	}
	return i
}

func (f graphFixture) node(t *testing.T, name string) store.Node {
	t.Helper()
	return f.Batch.Nodes[f.nodeIndex(t, name)]
}

func (f graphFixture) increment() store.Meta {
	m := f.Meta
	m.GitCommit = "d92cad17e08b"
	m.Mode = "incremental"
	m.AffectedFiles = 1
	m.Indexers = slices.Clone(m.Indexers)
	m.Indexers[0].Version = "0.2.x"
	m.UpdatedAt = m.UpdatedAt.Add(time.Minute)
	return m
}

func openStore(t *testing.T, path string) *store.Store {
	t.Helper()
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close graph store: %v", err)
		}
	})
	return s
}

func replace(t *testing.T, s *store.Store, b store.Batch, m store.Meta) {
	t.Helper()
	if err := s.Replace(b, m); err != nil {
		t.Fatalf("replace graph: %v", err)
	}
}

func requireNode(t *testing.T, s *store.Store, want store.Node) {
	t.Helper()
	got, found, err := s.Node(want.ID)
	if err != nil || !found || !reflect.DeepEqual(got, want) {
		t.Fatalf("Node(%q) = %+v, %t, %v, want %+v", want.ID, got, found, err, want)
	}
}

func compareNodeIDs(a, b store.Node) int {
	return cmp.Compare(a.ID, b.ID)
}

func compareEdgeKeys(a, b store.Edge) int {
	return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.To, b.To))
}

func requireNodes(t *testing.T, got, want []store.Node) {
	t.Helper()
	got, want = slices.Clone(got), slices.Clone(want)
	slices.SortFunc(got, compareNodeIDs)
	slices.SortFunc(want, compareNodeIDs)
	if !slices.EqualFunc(got, want, func(a, b store.Node) bool { return reflect.DeepEqual(a, b) }) {
		t.Fatalf("nodes = %+v, want %+v", got, want)
	}
}

func requireEdges(t *testing.T, got, want []store.Edge) {
	t.Helper()
	got, want = slices.Clone(got), slices.Clone(want)
	slices.SortFunc(got, compareEdgeKeys)
	slices.SortFunc(want, compareEdgeKeys)
	if !slices.Equal(got, want) {
		t.Fatalf("edges = %+v, want %+v", got, want)
	}
}

func requireMeta(t *testing.T, s *store.Store, want store.Meta) {
	t.Helper()
	got, err := s.Meta()
	got.UpdatedAt, want.UpdatedAt = got.UpdatedAt.UTC(), want.UpdatedAt.UTC()
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Meta() = %+v, %v, want %+v", got, err, want)
	}
}

func digest(t *testing.T, s *store.Store) string {
	t.Helper()
	got, err := s.Digest()
	if err != nil {
		t.Fatalf("Digest(): %v", err)
	}
	return got
}

func TestAC1_GraphRowsSurviveReopen(t *testing.T) {
	defer guard(t)
	f := loadFixture(t)
	path := filepath.Join(t.TempDir(), "graph.db")
	t.Run("write", func(t *testing.T) {
		defer guard(t)
		replace(t, openStore(t, path), f.Batch, f.Meta)
	})
	if t.Failed() {
		return
	}

	s := openStore(t, path)
	requireMeta(t, s, f.Meta)
	for _, want := range f.Batch.Nodes {
		requireNode(t, s, want)
		var outgoing []store.Edge
		for _, e := range f.Batch.Edges {
			if e.From == want.ID {
				outgoing = append(outgoing, e)
			}
		}
		got, err := s.Edges(want.ID, store.Out)
		if err != nil {
			t.Fatalf("Edges(%q, Out): %v", want.ID, err)
		}
		requireEdges(t, got, outgoing)
	}
}

func TestAC1_FindFiltersAndEdgeDirections(t *testing.T) {
	defer guard(t)
	f := loadFixture(t)
	s := openStore(t, filepath.Join(t.TempDir(), "graph.db"))
	replace(t, s, f.Batch, f.Meta)
	apply, settle := f.node(t, "ApplyCredit"), f.node(t, "Settle")
	settler, parse := f.node(t, "Settler"), f.node(t, "parseCoupon")

	for _, tc := range []struct {
		name string
		q    store.Query
		want []store.Node
	}{
		{"exact_not_prefix", store.Query{Name: settle.Name}, []store.Node{settle}},
		{"name_prefix", store.Query{NamePrefix: settle.Name}, []store.Node{settle, settler}},
		{"kind_language_path", store.Query{Kind: store.KindSymbol, Lang: "typescript", PathPrefix: "web/checkout/"}, []store.Node{parse}},
		{"nonmatching_kind", store.Query{Name: apply.Name, Kind: store.KindFile}, nil},
		{"nonmatching_language", store.Query{Name: apply.Name, Lang: "typescript"}, nil},
		{"nonmatching_path", store.Query{Name: apply.Name, PathPrefix: "web/"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			got, err := s.Find(tc.q)
			if err != nil {
				t.Fatal(err)
			}
			requireNodes(t, got, tc.want)
		})
	}
	got, err := s.Find(store.Query{NamePrefix: settle.Name, Limit: 1})
	if err != nil || len(got) != 1 || (got[0].ID != settle.ID && got[0].ID != settler.ID) {
		t.Fatalf("limited prefix query = %+v, %v, want one matching node", got, err)
	}

	for _, tc := range []struct {
		name string
		dir  store.Direction
	}{
		{"incoming", store.In},
		{"outgoing", store.Out},
		{"both", store.Both},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			got, err := s.Edges(apply.ID, tc.dir, store.EdgeCalls, store.EdgeDefines)
			if err != nil {
				t.Fatal(err)
			}
			var want []store.Edge
			for _, e := range f.Batch.Edges {
				incident := (tc.dir != store.Out && e.To == apply.ID) || (tc.dir != store.In && e.From == apply.ID)
				if incident && (e.Kind == store.EdgeCalls || e.Kind == store.EdgeDefines) {
					want = append(want, e)
				}
			}
			requireEdges(t, got, want)
		})
	}
}

func fileReplacement(t *testing.T, f graphFixture) store.Batch {
	t.Helper()
	file, symbol := f.node(t, "credit.go"), f.node(t, "ApplyCredit")
	file.ContentSHA256 = f.node(t, "broken.ts").ContentSHA256
	symbol.ID = strings.Replace(symbol.ID, "ApplyCredit", "IssueCredit", 1)
	symbol.Name = "IssueCredit"
	symbol.Signature = strings.Replace(symbol.Signature, "ApplyCredit", symbol.Name, 1)
	symbol.Doc = strings.Replace(symbol.Doc, "ApplyCredit", symbol.Name, 1)
	return store.Batch{
		Files: []string{file.ID},
		Nodes: []store.Node{file, symbol},
		Edges: []store.Edge{{From: file.ID, To: symbol.ID, Kind: store.EdgeDefines, Source: file.Source, Weight: 1}},
	}
}

func TestAC2_ReplaceTouchesOnlyOwnedRowsAndOutgoingEdges(t *testing.T) {
	defer guard(t)
	f := loadFixture(t)
	s := openStore(t, filepath.Join(t.TempDir(), "graph.db"))
	replace(t, s, f.Batch, f.Meta)
	update, next := fileReplacement(t, f), f.increment()
	replace(t, s, update, next)
	requireMeta(t, s, next)

	owner := update.Files[0]
	for _, n := range f.Batch.Nodes {
		switch {
		case n.Owner != owner:
			requireNode(t, s, n)
		case n.ID != owner:
			_, ok, err := s.Node(n.ID)
			if err != nil || ok {
				t.Fatalf("old node %q still exists or lookup failed: found=%t err=%v", n.ID, ok, err)
			}
		}
	}
	for _, n := range update.Nodes {
		requireNode(t, s, n)
	}
	var allAfter []store.Edge
	for _, n := range append(slices.Clone(f.Batch.Nodes), update.Nodes[1]) {
		if n.Owner == owner && n.ID != owner && n.ID != update.Nodes[1].ID {
			continue
		}
		got, err := s.Edges(n.ID, store.Out)
		if err != nil {
			t.Fatal(err)
		}
		allAfter = append(allAfter, got...)
	}

	var want []store.Edge
	for _, e := range f.Batch.Edges {
		removed := slices.ContainsFunc(f.Batch.Nodes, func(n store.Node) bool {
			return n.ID == e.From && n.Owner == owner
		})
		if !removed {
			want = append(want, e)
		}
	}
	want = append(want, update.Edges...)
	requireEdges(t, allAfter, want)
	stats, err := s.Stats()
	if err != nil {
		t.Fatal(err)
	}
	var count int
	for _, n := range stats.Edges {
		count += n
	}
	if count != len(want) || stats.Dangling != 1 {
		t.Fatalf("Stats() = %+v, want %d edges including one dangling call", stats, len(want))
	}
}

func TestAC2_ReplaceRollsBackOnEdgeInsertFailure(t *testing.T) {
	defer guard(t)
	f := loadFixture(t)
	path := filepath.Join(t.TempDir(), "graph.db")
	s := openStore(t, path)
	replace(t, s, f.Batch, f.Meta)
	before := digest(t, s)
	update, next := fileReplacement(t, f), f.increment()

	// The brief names the edges table. Fail the public write at its SQLite
	// insert boundary without relying on any column names or prevalidation.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close fault injection connection: %v", err)
		}
	})
	_, err = db.Exec(`CREATE TRIGGER reject_edge_insert BEFORE INSERT ON edges
		BEGIN SELECT RAISE(ABORT, 'injected edge insert error'); END`)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Replace(update, next); err == nil {
		t.Fatal("Replace succeeded despite the edge insert failure")
	}
	if got := digest(t, s); got != before {
		t.Fatalf("failed Replace changed the digest from %s to %s", before, got)
	}
	requireMeta(t, s, f.Meta)

	if _, err := db.Exec("DROP TRIGGER reject_edge_insert"); err != nil {
		t.Fatal(err)
	}
	replace(t, s, update, next)
	requireNode(t, s, update.Nodes[1])
	requireMeta(t, s, next)
}

func TestAC2_ReplaceRejectsInvalidRows(t *testing.T) {
	defer guard(t)
	f := loadFixture(t)
	s := openStore(t, filepath.Join(t.TempDir(), "graph.db"))
	replace(t, s, f.Batch, f.Meta)
	before := digest(t, s)
	for _, tc := range []struct {
		name   string
		change func(*store.Batch)
	}{
		{"wrong_id_prefix", func(b *store.Batch) { b.Nodes[1].ID = strings.Replace(b.Nodes[1].ID, "sym:", "file:", 1) }},
		{"unknown_node_kind", func(b *store.Batch) { b.Nodes[1].Kind = "unknown" }},
		{"unknown_language", func(b *store.Batch) { b.Nodes[1].Lang = "unknown" }},
		{"empty_name", func(b *store.Batch) { b.Nodes[1].Name = "" }},
		{"invalid_symbol_kind", func(b *store.Batch) { b.Nodes[1].SymbolKind = "unknown" }},
		{"invalid_range", func(b *store.Batch) {
			r := *b.Nodes[1].Range
			r.StartLine = 0
			b.Nodes[1].Range = &r
		}},
		{"empty_symbol_owner", func(b *store.Batch) { b.Nodes[1].Owner = "" }},
		{"unknown_node_source", func(b *store.Batch) { b.Nodes[1].Source = "unknown" }},
		{"unknown_edge_kind", func(b *store.Batch) { b.Edges[0].Kind = "unknown" }},
		{"empty_edge_from", func(b *store.Batch) { b.Edges[0].From = "" }},
		{"empty_edge_to", func(b *store.Batch) { b.Edges[0].To = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			b := fileReplacement(t, f)
			tc.change(&b)
			if err := s.Replace(b, f.increment()); err == nil {
				t.Fatal("Replace accepted an invalid row")
			}
			if got := digest(t, s); got != before {
				t.Fatalf("invalid input changed the digest from %s to %s", before, got)
			}
			requireMeta(t, s, f.Meta)
		})
	}
}

func TestAC3_NeighborsAreBreadthFirstBoundedAndUnique(t *testing.T) {
	defer guard(t)
	f := loadFixture(t)
	s := openStore(t, filepath.Join(t.TempDir(), "graph.db"))
	replace(t, s, f.Batch, f.Meta)
	apply, settle := f.node(t, "ApplyCredit"), f.node(t, "Settle")
	normalize, zebra := f.node(t, "normalizeCredit"), f.node(t, "Zebra")

	for _, tc := range []struct {
		name         string
		kind         store.EdgeKind
		depth, limit int
		want         []store.Node
		truncated    bool
	}{
		{"depth_zero", store.EdgeCalls, 0, 20, []store.Node{apply}, false},
		{"direct_calls", store.EdgeCalls, 1, 20, []store.Node{apply, settle, normalize}, false},
		{"second_hop_with_cycles", store.EdgeCalls, 2, 20, []store.Node{apply, settle, normalize, zebra}, false},
		{"limit_prefers_nearer_nodes", store.EdgeCalls, 2, 3, []store.Node{apply, settle, normalize}, true},
		{"other_edge_kind", store.EdgeReferences, 1, 20, []store.Node{apply, zebra}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			got, err := s.Neighbors(apply.ID, []store.EdgeKind{tc.kind}, tc.depth, tc.limit)
			if err != nil || got.Truncated != tc.truncated {
				t.Fatalf("Neighbors() truncated=%t err=%v, want truncated=%t", got.Truncated, err, tc.truncated)
			}
			requireNodes(t, got.Nodes, tc.want)
			for _, e := range got.Edges {
				if e.Kind != tc.kind {
					t.Fatalf("unexpected edge for filter %s: %+v", tc.kind, e)
				}
			}
			if tc.name == "second_hop_with_cycles" {
				var want []store.Edge
				for _, e := range f.Batch.Edges {
					if e.Kind == tc.kind {
						want = append(want, e)
					}
				}
				requireEdges(t, got.Edges, want)
			}
		})
	}
	if _, err := s.Neighbors(strings.Replace(apply.ID, "ApplyCredit", "Missing", 1), []store.EdgeKind{store.EdgeCalls}, 1, 20); err == nil {
		t.Fatal("Neighbors accepted an unknown start node")
	}
}

func TestAC4_InterfaceReturnsOnlyExportedSignaturesInNameOrder(t *testing.T) {
	defer guard(t)
	f := loadFixture(t)
	s := openStore(t, filepath.Join(t.TempDir(), "graph.db"))
	replace(t, s, f.Batch, f.Meta)

	for _, tc := range []struct {
		pkg   string
		names []string
	}{
		{"billing", []string{"ApplyCredit", "Settle", "Settler", "Zebra"}},
		{"checkout", []string{"parseCoupon"}},
	} {
		t.Run(tc.pkg, func(t *testing.T) {
			defer guard(t)
			got, err := s.Interface(f.node(t, tc.pkg).ID)
			if err != nil || len(got) != len(tc.names) {
				t.Fatalf("Interface(%s) = %+v, %v, want %d symbols", tc.pkg, got, err, len(tc.names))
			}
			for i, name := range tc.names {
				want := f.node(t, name)
				n := got[i]
				if n.ID != want.ID || n.Name != want.Name || n.Signature != want.Signature || n.Kind != store.KindSymbol || !n.Exported {
					t.Fatalf("Interface(%s)[%d] = %+v, want exported symbol %s with signature %q", tc.pkg, i, n, name, want.Signature)
				}
			}
		})
	}
}

func TestAC5_DigestMatchesCanonicalStreamAcrossOrderAndMetadata(t *testing.T) {
	defer guard(t)
	f := loadFixture(t)
	nodes, edges := slices.Clone(f.Batch.Nodes), slices.Clone(f.Batch.Edges)
	slices.SortFunc(nodes, compareNodeIDs)
	slices.SortFunc(edges, compareEdgeKeys)

	var stream []byte
	appendRow := func(row any) {
		wire, err := json.Marshal(row)
		if err != nil {
			t.Fatalf("marshal canonical row: %v", err)
		}
		stream = append(stream, wire...)
		stream = append(stream, '\n')
	}
	for _, node := range nodes {
		appendRow(node)
	}
	for _, edge := range edges {
		appendRow(edge)
	}
	want := fmt.Sprintf("%x", sha256.Sum256(stream))
	if f.Digest != want {
		t.Fatalf("fixture digest = %s, want canonical digest %s", f.Digest, want)
	}

	first := openStore(t, filepath.Join(t.TempDir(), "graph.db"))
	replace(t, first, f.Batch, f.Meta)
	if got := digest(t, first); got != want {
		t.Fatalf("Digest() = %s, want canonical fixture digest %s", got, want)
	}

	reversed := store.Batch{Files: slices.Clone(f.Batch.Files), Nodes: slices.Clone(f.Batch.Nodes), Edges: slices.Clone(f.Batch.Edges)}
	slices.Reverse(reversed.Files)
	slices.Reverse(reversed.Nodes)
	slices.Reverse(reversed.Edges)
	second := openStore(t, filepath.Join(t.TempDir(), "graph.db"))
	replace(t, second, reversed, f.increment())
	if got := digest(t, second); got != want {
		t.Fatalf("reversed input with different metadata produced %s, want %s", got, want)
	}
}

func TestAC5_DigestIncludesAllNodeFields(t *testing.T) {
	defer guard(t)
	f := loadFixture(t)

	for _, tc := range []struct {
		field  string
		node   string
		change func(*store.Node)
	}{
		{"id", "ApplyCredit", func(n *store.Node) { n.ID = strings.Replace(n.ID, " v1 ", " v2 ", 1) }},
		// The kind and ID prefix must agree, so a valid kind change also changes the ID.
		{"kind_and_id_prefix", "example.com/app", func(n *store.Node) {
			n.Kind = store.KindPackage
			n.ID = "pkg:" + n.Name
		}},
		{"symbol_kind", "ApplyCredit", func(n *store.Node) { n.SymbolKind = "method" }},
		{"lang", "index.ts", func(n *store.Node) { n.Lang = "go" }},
		{"name", "ApplyCredit", func(n *store.Node) { n.Name += "V2" }},
		{"path", "credit.go", func(n *store.Node) { n.Path = "billing/moved.go" }},
		{"range", "ApplyCredit", func(n *store.Node) {
			r := *n.Range
			r.EndCol++
			n.Range = &r
		}},
		{"signature", "ApplyCredit", func(n *store.Node) { n.Signature += " " }},
		{"doc", "ApplyCredit", func(n *store.Node) { n.Doc += " More detail." }},
		{"exported", "ApplyCredit", func(n *store.Node) { n.Exported = false }},
		{"content_sha256", "credit.go", func(n *store.Node) { n.ContentSHA256 = f.node(t, "broken.ts").ContentSHA256 }},
		{"source", "ApplyCredit", func(n *store.Node) { n.Source = "lsp" }},
		{"error", "broken.ts", func(n *store.Node) { n.Error += " Unexpected token." }},
		{"owner", "ApplyCredit", func(n *store.Node) { n.Owner = f.node(t, "ledger.go").ID }},
	} {
		t.Run(tc.field, func(t *testing.T) {
			defer guard(t)
			s := openStore(t, filepath.Join(t.TempDir(), "graph.db"))
			b := f.Batch
			b.Nodes = slices.Clone(b.Nodes)
			tc.change(&b.Nodes[f.nodeIndex(t, tc.node)])
			replace(t, s, b, f.Meta)
			if got := digest(t, s); got == f.Digest {
				t.Fatalf("changing node %s did not change the digest %s", tc.field, got)
			}
		})
	}
}

func TestAC5_DigestIncludesAllEdgeFields(t *testing.T) {
	defer guard(t)
	f := loadFixture(t)
	apply, normalize, zebra := f.node(t, "ApplyCredit"), f.node(t, "normalizeCredit"), f.node(t, "Zebra")
	i := slices.IndexFunc(f.Batch.Edges, func(e store.Edge) bool {
		return e.From == apply.ID && e.To == normalize.ID && e.Kind == store.EdgeCalls
	})
	if i < 0 {
		t.Fatal("fixture has no call from ApplyCredit to normalizeCredit")
	}

	for _, tc := range []struct {
		field  string
		change func(*store.Edge)
	}{
		{"from", func(e *store.Edge) { e.From = zebra.ID }},
		{"to", func(e *store.Edge) { e.To = f.node(t, "Settler").ID }},
		{"kind", func(e *store.Edge) { e.Kind = store.EdgeReferences }},
		{"source", func(e *store.Edge) { e.Source = "lsp" }},
		{"weight", func(e *store.Edge) { e.Weight++ }},
	} {
		t.Run(tc.field, func(t *testing.T) {
			defer guard(t)
			s := openStore(t, filepath.Join(t.TempDir(), "graph.db"))
			b := f.Batch
			b.Edges = slices.Clone(b.Edges)
			tc.change(&b.Edges[i])
			replace(t, s, b, f.Meta)
			if got := digest(t, s); got == f.Digest {
				t.Fatalf("changing edge %s did not change the digest %s", tc.field, got)
			}
		})
	}
}

func TestAC6_StatsCountsKindsAndDanglingEdges(t *testing.T) {
	defer guard(t)
	f := loadFixture(t)
	s := openStore(t, filepath.Join(t.TempDir(), "graph.db"))
	replace(t, s, f.Batch, f.Meta)
	want := store.Stats{
		Nodes: map[store.NodeKind]int{
			store.KindModule: 1, store.KindPackage: 2, store.KindFile: 5, store.KindSymbol: 6, store.KindTest: 1,
		},
		Edges: map[store.EdgeKind]int{
			store.EdgeContains: 6, store.EdgeDefines: 7, store.EdgeReferences: 1, store.EdgeCalls: 4,
			store.EdgeImports: 1, store.EdgeImplements: 1, store.EdgeCoveredBy: 1,
		},
	}
	got, err := s.Stats()
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("initial Stats() = %+v, %v, want %+v", got, err, want)
	}

	replace(t, s, fileReplacement(t, f), f.increment())
	want.Nodes[store.KindSymbol] = 4
	want.Edges[store.EdgeDefines] = 5
	want.Edges[store.EdgeReferences] = 0
	want.Edges[store.EdgeCalls] = 1
	want.Edges[store.EdgeImplements] = 0
	want.Edges[store.EdgeCoveredBy] = 0
	want.Dangling = 1
	got, err = s.Stats()
	if err != nil {
		t.Fatal(err)
	}
	// Zero-count kinds may be absent from a grouped count.
	for kind, count := range want.Nodes {
		if got.Nodes[kind] != count {
			t.Errorf("node count for %s = %d, want %d", kind, got.Nodes[kind], count)
		}
	}
	for kind, count := range want.Edges {
		if got.Edges[kind] != count {
			t.Errorf("edge count for %s = %d, want %d", kind, got.Edges[kind], count)
		}
	}
	if got.Dangling != want.Dangling {
		t.Errorf("dangling edges = %d, want %d", got.Dangling, want.Dangling)
	}
}
