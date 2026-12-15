package lsp

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func guard(t *testing.T) {
	if value := recover(); value != nil {
		t.Fatalf("panic: %v", value)
	}
}

func TestAC1_ColumnConversions(t *testing.T) {
	defer guard(t)
	// A, é, 界, 😀, and Z occupy 1, 2, 3, 4, and 1 bytes.
	const line = "Aé界😀Z"
	const invalid = "\xff\x80A"
	t.Run("byte to UTF-16", func(t *testing.T) {
		defer guard(t)
		for _, tc := range []struct {
			line     string
			in, want int
		}{
			{line, 0, 0}, {line, 1, 1}, {line, 2, 2}, {line, 3, 2},
			{line, 4, 3}, {line, 6, 3}, {line, 8, 5}, {line, 10, 5},
			{line, 11, 6}, {line, 100, 6},
			{invalid, 1, 1}, {invalid, 2, 2}, {invalid, 3, 3},
		} {
			if got := byteToUTF16(tc.line, tc.in); got != tc.want {
				t.Errorf("byteToUTF16(%q, %d) = %d, want %d", tc.line, tc.in, got, tc.want)
			}
		}
	})
	t.Run("UTF-16 to byte", func(t *testing.T) {
		defer guard(t)
		for _, tc := range []struct {
			line     string
			in, want int
		}{
			{line, -1, 0}, {line, 0, 0}, {line, 1, 1}, {line, 2, 3},
			{line, 3, 6}, {line, 4, 6}, {line, 5, 10}, {line, 6, 11},
			{line, 100, 11},
			{invalid, 1, 1}, {invalid, 2, 2}, {invalid, 3, 3},
		} {
			if got := utf16ToByte(tc.line, tc.in); got != tc.want {
				t.Errorf("utf16ToByte(%q, %d) = %d, want %d", tc.line, tc.in, got, tc.want)
			}
		}
	})
	t.Run("round trip at rune boundaries", func(t *testing.T) {
		defer guard(t)
		for _, offset := range []int{0, 1, 3, 6, 10, 11} {
			if got := utf16ToByte(line, byteToUTF16(line, offset)); got != offset {
				t.Errorf("byte offset %d round-tripped to %d", offset, got)
			}
		}
	})
}

type byteRange = struct{ StartLine, StartCol, EndLine, EndCol int }

func writeWireFile(t *testing.T, path, source string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAC2_LineCachePositions(t *testing.T) {
	defer guard(t)
	root := t.TempDir()
	path := filepath.Join(root, "source.go")
	missing := filepath.Join(root, "missing.go")
	writeWireFile(t, path, "aé😀\r\n界z\r\n")

	for _, tc := range []struct {
		name, path string
		line, col  int
		want       lspPosition
	}{
		{"second line", path, 2, 3, lspPosition{Line: 1, Character: 1}},
		{"CRLF excluded", path, 1, 8, lspPosition{Line: 0, Character: 4}},
		{"missing file", missing, 2, 42, lspPosition{Line: 1, Character: 42}},
		{"past last line", path, 10, 42, lspPosition{Line: 9, Character: 42}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			cache := &lineCache{files: make(map[string][]string)}
			got, err := cache.toLSPPosition(tc.path, tc.line, tc.col)
			if err != nil || got != tc.want {
				t.Fatalf("toLSPPosition = (%+v, %v), want (%+v, nil)", got, err, tc.want)
			}
		})
	}

	for _, tc := range []struct {
		name      string
		line, col int
	}{
		{"zero line", 0, 1},
		{"negative line", -1, 1},
		{"negative column", 1, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			cache := &lineCache{files: make(map[string][]string)}
			_, err := cache.toLSPPosition(path, tc.line, tc.col)
			var clientErr *Error
			if !errors.As(err, &clientErr) || clientErr == nil {
				t.Fatalf("invalid position returned error type %T, want *Error", err)
			}
		})
	}
}

func TestAC2_LineCacheRanges(t *testing.T) {
	defer guard(t)
	root := t.TempDir()
	path := filepath.Join(root, "source.go")
	missing := filepath.Join(root, "missing.go")
	writeWireFile(t, path, "aé😀\r\n界z\r\n")

	for _, tc := range []struct {
		name, path string
		wire       lspRange
		want       byteRange
	}{
		{
			"both endpoints converted", path,
			lspRange{Start: lspPosition{Line: 0, Character: 3}, End: lspPosition{Line: 1, Character: 1}},
			byteRange{StartLine: 1, StartCol: 3, EndLine: 2, EndCol: 3},
		},
		{
			"CRLF excluded", path,
			lspRange{Start: lspPosition{Line: 0, Character: 4}, End: lspPosition{Line: 1, Character: 30}},
			byteRange{StartLine: 1, StartCol: 7, EndLine: 2, EndCol: 4},
		},
		{
			"missing file", missing,
			lspRange{Start: lspPosition{Line: 0, Character: 40}, End: lspPosition{Line: 1, Character: 41}},
			byteRange{StartLine: 1, StartCol: 40, EndLine: 2, EndCol: 41},
		},
		{
			"one endpoint past last line", path,
			lspRange{Start: lspPosition{Line: 1, Character: 1}, End: lspPosition{Line: 9, Character: 42}},
			byteRange{StartLine: 2, StartCol: 3, EndLine: 10, EndCol: 42},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			cache := &lineCache{files: make(map[string][]string)}
			if got := cache.fromLSPRange(tc.path, tc.wire); got != tc.want {
				t.Fatalf("fromLSPRange = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestAC2_LineCacheReadsFileOnce(t *testing.T) {
	defer guard(t)
	path := filepath.Join(t.TempDir(), "source.go")
	writeWireFile(t, path, "aé\r\n")
	cache := newLineCache()
	if cache == nil || cache.files == nil || len(cache.files) != 0 {
		t.Fatal("newLineCache must return a cache with an empty, non-nil files map")
	}
	if got, err := cache.toLSPPosition(path, 1, 3); err != nil || got != (lspPosition{Character: 2}) {
		t.Fatalf("first read = (%+v, %v), want line 0, character 2", got, err)
	}

	writeWireFile(t, path, "abc\r\n")
	wire := lspRange{End: lspPosition{Character: 2}}
	want := byteRange{StartLine: 1, EndLine: 1, EndCol: 3}
	if got := cache.fromLSPRange(path, wire); got != want {
		t.Fatalf("cached range after rewrite = %+v, want %+v", got, want)
	}
	if got, err := newLineCache().toLSPPosition(path, 1, 3); err != nil || got != (lspPosition{Character: 3}) {
		t.Fatalf("fresh cache after rewrite = (%+v, %v), want line 0, character 3", got, err)
	}
}

func TestAC3_ResolvePath(t *testing.T) {
	defer guard(t)
	root := t.TempDir()
	for _, tc := range []struct{ name, input, want string }{
		{"relative", "nested/.././main.go", filepath.Join(root, "main.go")},
		{"absolute", "/another/nested/.././main.go", "/another/main.go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			if got := resolvePath(root, tc.input); got != tc.want {
				t.Fatalf("resolvePath(%q, %q) = %q, want %q", root, tc.input, got, tc.want)
			}
		})
	}
}

func TestAC3_FileURIs(t *testing.T) {
	defer guard(t)
	for _, tc := range []struct{ name, path, uri string }{
		{"reserved characters", "/work tree/a#b?c%d.go", "file:///work%20tree/a%23b%3Fc%25d.go"},
		{"drive letter", "C:/work tree/a.go", "file:///C:/work%20tree/a.go"},
	} {
		t.Run("encode "+tc.name, func(t *testing.T) {
			defer guard(t)
			if got := pathToURI(tc.path); got != tc.uri {
				t.Fatalf("pathToURI(%q) = %q, want %q", tc.path, got, tc.uri)
			}
		})
		t.Run("decode "+tc.name, func(t *testing.T) {
			defer guard(t)
			if got := uriToPath(tc.uri); got != tc.path {
				t.Fatalf("uriToPath(%q) = %q, want %q", tc.uri, got, tc.path)
			}
		})
	}
	for _, uri := range []string{"https://example.test/x%20y", "file:///bad%xx"} {
		t.Run(uri, func(t *testing.T) {
			defer guard(t)
			if got := uriToPath(uri); got != uri {
				t.Fatalf("uriToPath(%q) = %q, want input unchanged", uri, got)
			}
		})
	}
}

func TestAC3_LanguageIDs(t *testing.T) {
	defer guard(t)
	for _, tc := range []struct{ path, want string }{
		{"main.go", "go"}, {"main.ts", "typescript"}, {"main.MTS", "typescript"},
		{"main.cts", "typescript"}, {"View.tsx", "typescriptreact"},
		{"main.js", "javascript"}, {"main.mjs", "javascript"}, {"main.CJS", "javascript"},
		{"View.jsx", "javascriptreact"}, {"main.PY", "python"},
		{"main.txt", "plaintext"}, {"README", "plaintext"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			defer guard(t)
			if got := languageID(tc.path); got != tc.want {
				t.Fatalf("languageID(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

const wireA = `"file:///workspace/a%20file.go"`
const wireZ = `"file:///workspace/z.go"`

// In the fixture source a, é, and 😀 occupy 1, 2, and 4 bytes,
// giving the end of the line byte column 7 and UTF-16 column 4.
const wholeWireRange = `{"start":{"line":0,"character":0},"end":{"line":0,"character":4}}`
const remainderWireRange = `{"start":{"line":0,"character":2},"end":{"line":0,"character":4}}`
const selectedWireRange = `{"start":{"line":0,"character":1},"end":{"line":0,"character":2}}`

func wireWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"a file.go", "z.go"} {
		writeWireFile(t, filepath.Join(root, name), "aé😀\n")
	}
	return root
}

func workspaceMessage(t *testing.T, root, raw string) json.RawMessage {
	t.Helper()
	base := (&url.URL{Scheme: "file", Path: filepath.ToSlash(root)}).String()
	message := json.RawMessage(strings.ReplaceAll(raw, "file:///workspace/", base+"/"))
	if !json.Valid(message) {
		t.Fatalf("invalid wire fixture: %s", message)
	}
	return message
}

func TestAC4_DecodeLocations(t *testing.T) {
	defer guard(t)
	root := wireWorkspace(t)
	full := Location{Path: filepath.Join(root, "a file.go"), Range: byteRange{StartLine: 1, EndLine: 1, EndCol: 7}}
	selected := Location{Path: full.Path, Range: byteRange{StartLine: 1, StartCol: 1, EndLine: 1, EndCol: 3}}
	other := Location{Path: filepath.Join(root, "z.go"), Range: selected.Range}
	location := `{"uri":` + wireA + `,"range":` + wholeWireRange + `}`
	otherLocation := `{"uri":` + wireZ + `,"range":` + selectedWireRange + `}`
	for _, tc := range []struct {
		name, raw string
		want      []Location
	}{
		{"null", "null", nil},
		{"single location", location, []Location{full}},
		{"location array", "[" + location + "," + otherLocation + "]", []Location{full, other}},
		{"link selection wins", `[{"targetUri":` + wireA + `,"targetRange":` + wholeWireRange + `,"targetSelectionRange":` + selectedWireRange + `}]`, []Location{selected}},
		{"link falls back to target range", `[{"targetUri":` + wireA + `,"targetRange":` + wholeWireRange + `}]`, []Location{full}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			cache := &lineCache{files: make(map[string][]string)}
			got, err := decodeLocations(workspaceMessage(t, root, tc.raw), cache)
			if err != nil || len(got) != len(tc.want) || (tc.want == nil && got != nil) {
				t.Fatalf("decodeLocations = (%#v, %v), want (%#v, nil)", got, err, tc.want)
			}
			for _, location := range tc.want {
				if !slices.Contains(got, location) {
					t.Errorf("decodeLocations = %+v, missing %+v", got, location)
				}
			}
		})
	}
}

func TestAC4_DecodeHover(t *testing.T) {
	defer guard(t)
	const fenced = "```go\nfunc F()\n```"
	// The MarkedString cases use the examples from graph.lsp and the
	// frozen P2-04 hover exchange. The markup case checks verbatim output.
	for _, tc := range []struct{ name, raw, want string }{
		{"null", "null", ""},
		// Recorded from gopls v0.24.0 in the frozen P2-04 hover exchange.
		{"recorded gopls markdown", "{\"contents\":{\"kind\":\"markdown\",\"value\":\"```go\\nfunc ApplyCredit()\\n```\\n\\n---\\n\\n[`fixture.ApplyCredit` on pkg.go.dev](https://pkg.go.dev/example.com/lspfixture#ApplyCredit)\"},\"range\":{\"start\":{\"line\":3,\"character\":13},\"end\":{\"line\":3,\"character\":24}}}", "```go\nfunc ApplyCredit()\n```\n\n---\n\n[`fixture.ApplyCredit` on pkg.go.dev](https://pkg.go.dev/example.com/lspfixture#ApplyCredit)"},
		{"absent contents", "{}", ""},
		{"markup", `{"contents":{"kind":"markdown","value":"  documentation\n\n"}}`, "  documentation\n\n"},
		{"marked string", `{"contents":"F does it."}`, "F does it."},
		{"marked object", `{"contents":{"language":"go","value":"func F()"}}`, fenced},
		{"marked array", `{"contents":[{"language":"go","value":"func F()"},"F does it."]}`, fenced + "\n\nF does it."},
		{"empty array", `{"contents":[]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			if got, err := decodeHover(json.RawMessage(tc.raw)); err != nil || got != tc.want {
				t.Fatalf("decodeHover = (%q, %v), want (%q, nil)", got, err, tc.want)
			}
		})
	}
}

func TestAC4_DecodeSymbols(t *testing.T) {
	defer guard(t)
	root := wireWorkspace(t)
	for _, tc := range []struct {
		name, raw string
		want      []Symbol
	}{
		{"null", "null", nil},
		{
			"ranged location and known kind",
			`[{"name":"F","kind":12,"location":{"uri":` + wireA + `,"range":` + wholeWireRange + `}}]`,
			[]Symbol{{Name: "F", Kind: "function", Location: Location{
				Path: filepath.Join(root, "a file.go"), Range: byteRange{StartLine: 1, EndLine: 1, EndCol: 7},
			}}},
		},
		{
			"rangeless location and unknown kind",
			`[{"name":"Other","kind":99,"location":{"uri":` + wireZ + `}}]`,
			[]Symbol{{Name: "Other", Kind: "unknown", Location: Location{Path: filepath.Join(root, "z.go")}}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			cache := &lineCache{files: make(map[string][]string)}
			if got, err := decodeSymbols(workspaceMessage(t, root, tc.raw), cache); err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("decodeSymbols = (%+v, %v), want (%+v, nil)", got, err, tc.want)
			}
		})
	}
}

func TestAC4_DecodeWorkspaceEdit(t *testing.T) {
	defer guard(t)
	root := wireWorkspace(t)
	r := byteRange{StartLine: 1, EndLine: 1, EndCol: 7}
	aFirst := Edit{
		Path: filepath.Join(root, "a file.go"), Range: byteRange{StartLine: 1, StartCol: 1, EndLine: 1, EndCol: 3},
		NewText: "first a",
	}
	aSecond := Edit{
		Path: aFirst.Path, Range: byteRange{StartLine: 1, StartCol: 3, EndLine: 1, EndCol: 7},
		NewText: "second a",
	}
	z := Edit{Path: filepath.Join(root, "z.go"), Range: r, NewText: "z"}

	const fromA = `[{"range":` + selectedWireRange + `,"newText":"first a"},{"range":` + remainderWireRange + `,"newText":"second a"}]`
	const fromZ = `[{"range":` + wholeWireRange + `,"newText":"z"}]`
	const changes = `{"changes":{` + wireZ + `:` + fromZ + `,` + wireA + `:` + fromA + `}`
	const create = `{"kind":"create","uri":"file:///workspace/created.go"}`
	const rename = `{"kind":"rename","oldUri":"file:///workspace/old.go","newUri":"file:///workspace/new.go"}`
	const remove = `{"kind":"delete","uri":"file:///workspace/deleted.go"}`
	const documentZ = `{"textDocument":{"uri":` + wireZ + `,"version":null},"edits":` + fromZ + `}`
	const documentA = `{"textDocument":{"uri":` + wireA + `,"version":null},"edits":` + fromA + `}`
	for _, tc := range []struct {
		name, raw string
		want      []Edit
	}{
		{"null", "null", nil},
		{"changes order", changes + "}", []Edit{aFirst, aSecond, z}},
		{"empty documentChanges fall back", changes + `,"documentChanges":[]}`, []Edit{aFirst, aSecond, z}},
		{
			"document order and resource operation filtering",
			changes + `,"documentChanges":[` + create + "," + documentZ + "," + rename + "," + documentA + "," + remove + "]}",
			[]Edit{z, aFirst, aSecond},
		},
		{"resource-only documentChanges still win", changes + `,"documentChanges":[` + create + "]}", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			cache := &lineCache{files: make(map[string][]string)}
			if got, err := decodeWorkspaceEdit(workspaceMessage(t, root, tc.raw), cache); err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("decodeWorkspaceEdit = (%+v, %v), want (%+v, nil)", got, err, tc.want)
			}
		})
	}
}

func TestAC4_PrepareRenameResult(t *testing.T) {
	defer guard(t)
	for _, tc := range []struct {
		name, raw string
		want      bool
	}{
		{"null", "null", false},
		{"range", wholeWireRange, true},
		{"range and placeholder", `{"range":` + wholeWireRange + `,"placeholder":"F"}`, true},
		{"default allow", `{"defaultBehavior":true}`, true},
		{"default refuse", `{"defaultBehavior":false}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			if got, err := isPrepareRenameOK(json.RawMessage(tc.raw)); err != nil || got != tc.want {
				t.Fatalf("isPrepareRenameOK = (%t, %v), want (%t, nil)", got, err, tc.want)
			}
		})
	}
}

func TestAC4_PrepareRenameCapability(t *testing.T) {
	defer guard(t)
	for _, tc := range []struct {
		name string
		raw  json.RawMessage
		want bool
	}{
		{"absent", nil, true},
		{"null", json.RawMessage("null"), true},
		{"boolean true", json.RawMessage("true"), false},
		{"boolean false", json.RawMessage("false"), false},
		{"options absent", json.RawMessage("{}"), true},
		{"options enabled", json.RawMessage(`{"prepareProvider":true}`), true},
		{"options disabled", json.RawMessage(`{"prepareProvider":false}`), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			if got := supportsPrepareRename(tc.raw); got != tc.want {
				t.Fatalf("supportsPrepareRename(%s) = %t, want %t", tc.raw, got, tc.want)
			}
		})
	}
}

func TestAC4_SymbolKindSpellings(t *testing.T) {
	defer guard(t)
	// Values 1–26 are ordered as in the graph.lsp contract's numeric mapping.
	kinds := []string{
		"file", "module", "namespace", "package", "class", "method", "field",
		"field", "method", "enum", "interface", "function", "var", "const",
		"string", "number", "boolean", "array", "object", "key", "null",
		"const", "type", "event", "operator", "type_parameter",
	}
	for i, want := range kinds {
		n := i + 1
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			defer guard(t)
			if got := SymbolKind(n); got != want {
				t.Fatalf("SymbolKind(%d) = %q, want %q", n, got, want)
			}
		})
	}
	for _, n := range []int{-1, 0, 27, 99} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			defer guard(t)
			if got := SymbolKind(n); got != "unknown" {
				t.Fatalf("SymbolKind(%d) = %q, want unknown", n, got)
			}
		})
	}
}
