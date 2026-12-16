package lsp_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/graph/lsp"
)

func TestRealLanguageServers(t *testing.T) {
	defer guard(t)
	for _, server := range []struct {
		command    []string
		configFile string
		config     string
		path       string
		source     string
	}{
		{
			command:    []string{"gopls"},
			configFile: "go.mod",
			config:     "module example.com/lspfixture\n\ngo 1.22\n",
			path:       "fixture.go",
			source:     "package fixture\n\nfunc ApplyCredit() {}\nfunc use() { ApplyCredit() }\n",
		},
		{
			command:    []string{"typescript-language-server", "--stdio"},
			configFile: "tsconfig.json",
			config:     "{\"compilerOptions\": {\"noEmit\": true}, \"files\": [\"fixture.ts\"]}\n",
			path:       "fixture.ts",
			source:     "export {};\n\nfunction ApplyCredit() {}\nfunction use() { ApplyCredit(); }\n",
		},
	} {
		t.Run(server.command[0], func(t *testing.T) {
			defer guard(t)
			executable, err := exec.LookPath(server.command[0])
			if err != nil {
				t.Skipf("%s is unavailable: %v", server.command[0], err)
			}
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, server.path)
			writeFile(t, filepath.Join(root, server.configFile), []byte(server.config))
			writeFile(t, path, []byte(server.source))

			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			t.Cleanup(cancel)
			client, err := lsp.Start(ctx, lsp.Config{
				Command: append([]string{executable}, server.command[1:]...),
				Root:    root, Timeout: 30 * time.Second,
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				defer guard(t)
				if err := client.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
			})
			const originalName = "ApplyCredit"
			lines := strings.Split(server.source, "\n")
			defCol := strings.Index(lines[2], originalName)
			useCol := strings.Index(lines[3], originalName)

			definition, err := client.Definition(ctx, path, 4, useCol+1)
			if err != nil {
				t.Fatal(err)
			}
			def := sourceLocation(server.path, 3, defCol, originalName)
			use := sourceLocation(server.path, 4, useCol, originalName)
			assertSet(t, relativeLocations(t, root, definition), []lsp.Location{def})
			references, err := client.References(ctx, path, 4, useCol+1, true)
			if err != nil {
				t.Fatal(err)
			}
			assertSet(t, relativeLocations(t, root, references), []lsp.Location{def, use})

			hover, err := client.Hover(ctx, path, 4, useCol+1)
			if err != nil || !strings.Contains(hover, originalName) {
				t.Fatalf("hover = %q, err = %v, want the %s signature", hover, err, originalName)
			}
			symbols, err := client.WorkspaceSymbols(ctx, originalName)
			if err != nil {
				t.Fatal(err)
			}
			if !slicesContainSymbol(t, root, symbols, originalName, def) {
				t.Fatalf("workspace symbols = %+v, want %s in %s", symbols, originalName, server.path)
			}

			const newName = "RecordCredit"
			edits, err := client.Rename(ctx, path, 4, useCol+1, newName)
			if err != nil {
				t.Fatal(err)
			}
			for index := range edits {
				edits[index].Path = relativePath(t, root, edits[index].Path)
			}
			assertSet(t, edits, []lsp.Edit{
				{Path: def.Path, Range: def.Range, NewText: newName},
				{Path: use.Path, Range: use.Range, NewText: newName},
			})
			if got := string(readFile(t, path)); got != server.source {
				t.Fatalf("rename modified workspace source: %q", got)
			}
		})
	}
}

func sourceLocation(path string, line, col int, name string) lsp.Location {
	location := lsp.Location{Path: path}
	location.Range.StartLine = line
	location.Range.EndLine = line
	location.Range.StartCol = col
	location.Range.EndCol = col + len(name)
	return location
}

func relativeLocations(t *testing.T, root string, locations []lsp.Location) []lsp.Location {
	t.Helper()
	for index := range locations {
		locations[index].Path = relativePath(t, root, locations[index].Path)
	}
	return locations
}

func slicesContainSymbol(t *testing.T, root string, symbols []lsp.Symbol, name string, def lsp.Location) bool {
	t.Helper()
	for _, symbol := range symbols {
		if symbol.Name == name && symbol.Kind == "function" &&
			relativePath(t, root, symbol.Location.Path) == def.Path &&
			symbol.Location.Range.StartLine == def.Range.StartLine {
			return true
		}
	}
	return false
}
