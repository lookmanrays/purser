package syntax_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/lookmanrays/purser/internal/graph/store"
	"github.com/lookmanrays/purser/internal/graph/syntax"
)

type fixtureGolden struct {
	Files        []string
	PackageID    string `json:"package_id"`
	Declarations []declaration
	Imports      []importEdge
}

type declaration struct {
	File             string
	Name             string
	Kinds            []string
	Exported         bool
	Line             int
	Signature        string
	Doc              string
	RangeStartTokens []string `json:"range_start_tokens"`
}

type importEdge struct{ From, To string }

func guard(t *testing.T) {
	if value := recover(); value != nil {
		t.Fatalf("panic: %v", value)
	}
}

func readFixture(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// The fixtures decode into typed fields, including the integer line numbers.
func readJSON(t *testing.T, path string, target any) {
	t.Helper()
	if err := json.Unmarshal(readFixture(t, path), target); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}

func loadGolden(t *testing.T, repo string) fixtureGolden {
	t.Helper()
	var golden fixtureGolden
	readJSON(t, filepath.Join(repo, "golden.json"), &golden)
	return golden
}

func requireTypeScript(t *testing.T, repo string) {
	t.Helper()
	if os.Getenv("PURSER_TYPESCRIPT") != "" {
		return
	}
	_, err := os.Stat(filepath.Join(repo, "node_modules", "typescript", "package.json"))
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("set PURSER_TYPESCRIPT or install TypeScript in the fixture's node_modules")
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestAC1_GoDeclarationsAndImportsMatchGolden(t *testing.T) {
	defer guard(t)
	for _, fixture := range []string{"go", "go-extra"} {
		t.Run(fixture, func(t *testing.T) {
			defer guard(t)
			repo := filepath.Join("testdata", fixture)
			golden := loadGolden(t, repo)
			batches, err := syntax.ExtractGo(repo, golden.Files)
			if err != nil {
				t.Fatal(err)
			}
			checkGolden(t, repo, "go", golden, batches)
		})
	}
}

func TestAC2_TypeScriptDeclarationsExportsAndImportsMatchGolden(t *testing.T) {
	defer guard(t)
	repo := filepath.Join("testdata", "ts")
	requireTypeScript(t, repo)
	golden := loadGolden(t, repo)
	batches, err := syntax.ExtractTS(t.Context(), repo, golden.Files)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, repo, "typescript", golden, batches)
}

func TestAC3_SyntaxErrorKeepsFileAndDoesNotStopExtraction(t *testing.T) {
	defer guard(t)
	repo := copyFixture(t, filepath.Join("testdata", "go"))
	const broken = "broken.go"
	if err := os.WriteFile(filepath.Join(repo, broken), []byte("package counter\nfunc Broken(\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	golden := loadGolden(t, repo)
	batches, err := syntax.ExtractGo(repo, append([]string{broken}, golden.Files...))
	if err != nil {
		t.Fatalf("a parse error must stay in the file node: %v", err)
	}

	var healthy []store.Batch
	brokenID := "file:" + broken
	found := false
	for _, batch := range batches {
		if !slices.Contains(batch.Files, brokenID) {
			healthy = append(healthy, batch)
			continue
		}
		if found || !slices.Equal(batch.Files, []string{brokenID}) {
			t.Fatalf("expected a single batch for %s, got %+v", brokenID, batch.Files)
		}
		found = true
		file := requireFileNode(t, batch, brokenID, broken, "go")
		if strings.TrimSpace(file.Error) == "" {
			t.Errorf("%s is missing a parse error", brokenID)
		}
	}
	if !found {
		t.Fatalf("missing batch for %s", brokenID)
	}
	checkGolden(t, repo, "go", golden, healthy)
}

func TestAC4_MissingTypeScriptDoesNotPreventGoExtraction(t *testing.T) {
	defer guard(t)
	t.Setenv("PURSER_TYPESCRIPT", "")
	if err := os.Unsetenv("PURSER_TYPESCRIPT"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NODE_PATH", "")

	t.Run("typescript_missing", func(t *testing.T) {
		defer guard(t)
		repo := t.TempDir()
		fixture := filepath.Join("testdata", "ts")
		for _, name := range []string{"package.json", "tsconfig.json", "index.ts", "lib.ts"} {
			if err := os.WriteFile(filepath.Join(repo, name), readFixture(t, filepath.Join(fixture, name)), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		golden := loadGolden(t, fixture)
		_, err := syntax.ExtractTS(t.Context(), repo, golden.Files)
		if err == nil || !strings.Contains(err.Error(), "typescript_missing") {
			t.Fatalf("ExtractTS error = %v, want typescript_missing", err)
		}
	})

	t.Run("go", func(t *testing.T) {
		defer guard(t)
		repo := filepath.Join("testdata", "go")
		golden := loadGolden(t, repo)
		batches, err := syntax.ExtractGo(repo, golden.Files)
		if err != nil {
			t.Fatal(err)
		}
		checkGolden(t, repo, "go", golden, batches)
	})
}

func TestAC5_SyntaxAndSCIPSymbolIDsAreDisjoint(t *testing.T) {
	defer guard(t)
	t.Run("go", func(t *testing.T) {
		defer guard(t)
		repo := filepath.Join("testdata", "go")
		batches, err := syntax.ExtractGo(repo, loadGolden(t, repo).Files)
		if err != nil {
			t.Fatal(err)
		}
		assertDisjoint(t, repo, batches)
	})
	t.Run("typescript", func(t *testing.T) {
		defer guard(t)
		repo := filepath.Join("testdata", "ts")
		requireTypeScript(t, repo)
		batches, err := syntax.ExtractTS(t.Context(), repo, loadGolden(t, repo).Files)
		if err != nil {
			t.Fatal(err)
		}
		assertDisjoint(t, repo, batches)
	})
}

func copyFixture(t *testing.T, source string) string {
	t.Helper()
	repo := t.TempDir()
	if err := os.CopyFS(repo, os.DirFS(source)); err != nil {
		t.Fatal(err)
	}
	return repo
}

func assertDisjoint(t *testing.T, repo string, batches []store.Batch) {
	t.Helper()
	var scip struct{ IDs []string }
	readJSON(t, filepath.Join(repo, "scip-symbols.json"), &scip)
	if len(scip.IDs) == 0 {
		t.Fatal("SCIP fixture has no symbol IDs")
	}
	sawSymbol := false
	for _, batch := range batches {
		for _, node := range batch.Nodes {
			if node.Kind != store.KindSymbol {
				continue
			}
			sawSymbol = true
			if slices.Contains(scip.IDs, node.ID) {
				t.Errorf("syntax symbol %s collides with SCIP", node.ID)
			}
		}
	}
	if !sawSymbol {
		t.Error("syntax extraction returned no symbols to compare")
	}
}

func checkGolden(t *testing.T, repo, lang string, golden fixtureGolden, batches []store.Batch) {
	t.Helper()
	wantFiles := make(map[string]string)
	for _, file := range golden.Files {
		wantFiles["file:"+file] = file
	}
	if len(batches) != len(wantFiles) {
		t.Fatalf("got %d batches, want one for each of %v", len(batches), golden.Files)
	}

	symbols := make(map[string]store.Node)
	imports := make(map[importEdge]bool)
	packages := make(map[string]bool)
	for _, batch := range batches {
		if len(batch.Files) != 1 {
			t.Fatalf("batch.Files = %v, want one file ID", batch.Files)
		}
		fileID := batch.Files[0]
		file, ok := wantFiles[fileID]
		if !ok {
			t.Fatalf("unexpected or repeated file batch %s", fileID)
		}
		delete(wantFiles, fileID)

		node := requireFileNode(t, batch, fileID, file, lang)
		if node.Error != "" {
			t.Errorf("unexpected parse error for %s: %s", fileID, node.Error)
		}
		for _, node := range batch.Nodes {
			if node.Source != "syntax" || node.Lang != lang {
				t.Errorf("%s has source %q and language %q, want syntax and %s", node.ID, node.Source, node.Lang, lang)
			}
			switch node.Kind {
			case store.KindModule, store.KindPackage:
				if node.Owner != "" {
					t.Errorf("%s owner = %q, want empty", node.ID, node.Owner)
				}
				if node.Kind == store.KindPackage {
					packages[node.ID] = true
				}
			case store.KindSymbol:
				if node.Owner != fileID || node.Path != file {
					t.Errorf("%s owner and path = %q, %q, want %q, %q", node.ID, node.Owner, node.Path, fileID, file)
				}
				// TypeScript's golden describes top-level declarations.
				if lang == "typescript" && node.SymbolKind == "method" {
					continue
				}
				if _, exists := symbols[node.ID]; exists {
					t.Errorf("repeated symbol %s", node.ID)
				}
				symbols[node.ID] = node
			}
		}
		for _, edge := range batch.Edges {
			if edge.Source != "syntax" {
				t.Errorf("edge %+v has source %q, want syntax", edge, edge.Source)
			}
			if edge.Kind == store.EdgeImports {
				imports[importEdge{From: edge.From, To: edge.To}] = true
			}
		}
	}
	if !packages[golden.PackageID] {
		t.Errorf("package %s missing from %v", golden.PackageID, slices.Sorted(maps.Keys(packages)))
	}
	wantImports := make(map[importEdge]bool)
	for _, edge := range golden.Imports {
		wantImports[edge] = true
	}
	if !maps.Equal(imports, wantImports) {
		t.Errorf("imports = %v, want %v", imports, golden.Imports)
	}

	for _, want := range golden.Declarations {
		id := "sym:syntax:" + lang + ":" + want.File + ":" + want.Name
		node, ok := symbols[id]
		if !ok {
			t.Errorf("missing declaration %s", id)
			continue
		}
		delete(symbols, id)
		checkDeclaration(t, repo, want, node)
	}
	if len(symbols) != 0 {
		t.Errorf("unexpected declarations: %v", slices.Sorted(maps.Keys(symbols)))
	}
}

func requireFileNode(t *testing.T, batch store.Batch, id, path, lang string) store.Node {
	t.Helper()
	var file store.Node
	for _, node := range batch.Nodes {
		if node.Kind != store.KindFile {
			continue
		}
		if file.ID != "" || node.ID != id {
			t.Fatalf("unexpected file node %q in batch for %s", node.ID, id)
		}
		file = node
	}
	if file.ID == "" {
		t.Fatalf("missing file node %s", id)
	}
	if file.Owner != id || file.Path != path || file.Lang != lang || file.Source != "syntax" {
		t.Errorf("file node %+v, want owner %s, path %s, language %s and source syntax", file, id, path, lang)
	}
	return file
}

func checkDeclaration(t *testing.T, repo string, want declaration, node store.Node) {
	t.Helper()
	if !slices.Contains(want.Kinds, node.SymbolKind) || node.Exported != want.Exported {
		t.Errorf("%s kind and exported = %q, %t, want one of %v and %t", node.ID, node.SymbolKind, node.Exported, want.Kinds, want.Exported)
	}
	if want.Doc != "" && strings.TrimSpace(node.Doc) != want.Doc {
		t.Errorf("%s doc = %q, want %q", node.ID, node.Doc, want.Doc)
	}
	if want.Signature != "" && !strings.Contains(withoutSpace(node.Signature), withoutSpace(want.Signature)) {
		t.Errorf("%s signature = %q, want declaration %q", node.ID, node.Signature, want.Signature)
	}
	checkRange(t, repo, want, node)
}

func withoutSpace(text string) string {
	return strings.Join(strings.Fields(text), "")
}

func checkRange(t *testing.T, repo string, want declaration, node store.Node) {
	t.Helper()
	lines := strings.Split(string(readFixture(t, filepath.Join(repo, want.File))), "\n")
	r := node.Range
	if r == nil || r.StartLine != want.Line || r.EndLine < r.StartLine || r.EndLine > len(lines) {
		t.Fatalf("%s range = %+v, want a range on declaration line %d", node.ID, r, want.Line)
	}
	start, end := lines[r.StartLine-1], lines[r.EndLine-1]
	if !byteBoundary(start, r.StartCol) || !byteBoundary(end, r.EndCol) ||
		(r.StartLine == r.EndLine && r.StartCol >= r.EndCol) {
		t.Errorf("%s range %+v does not span UTF-8 byte positions in the source", node.ID, r)
	}
	if len(want.RangeStartTokens) > 0 {
		var columns []int
		for _, token := range want.RangeStartTokens {
			column := strings.Index(start, token)
			if column < 0 {
				t.Fatalf("golden start token %q is missing from %s:%d", token, want.File, want.Line)
			}
			columns = append(columns, column)
		}
		if !slices.Contains(columns, r.StartCol) {
			t.Errorf("%s start column = %d, want one of the source token byte offsets %v", node.ID, r.StartCol, columns)
		}
	}
}

func byteBoundary(line string, column int) bool {
	return column == len(line) || (column >= 0 && column < len(line) && utf8.RuneStart(line[column]))
}
