package scip_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/graph/scip"
	"github.com/lookmanrays/purser/internal/graph/store"
)

var indexerFixtures = []struct {
	lang    scip.Lang
	fixture string
	tool    string
	files   []string
}{
	{scip.Go, "go", "scip-go", []string{"go.mod", "counter.go", "counter_test.go"}},
	{scip.TypeScript, "ts", "scip-typescript", []string{"package.json", "tsconfig.json", "index.ts", "lib.ts"}},
}

func TestAC5_MissingIndexer(t *testing.T) {
	defer guard(t)
	for _, tc := range indexerFixtures {
		t.Run(tc.tool, func(t *testing.T) {
			defer guard(t)
			t.Setenv("PATH", t.TempDir())
			repo := copyRepo(t, tc.fixture, tc.files)
			_, err := scip.Detect(tc.lang)
			assertMissingIndexer(t, err, tc.tool)

			_, err = scip.Run(t.Context(), repo, tc.lang, nil)
			assertMissingIndexer(t, err, tc.tool)
		})
	}
}

func TestAC6_IndexerFailureAndTimeout(t *testing.T) {
	defer guard(t)
	for _, tc := range indexerFixtures {
		t.Run(tc.tool, func(t *testing.T) {
			defer guard(t)
			repo := copyRepo(t, tc.fixture, tc.files)

			t.Run("stderr", func(t *testing.T) {
				defer guard(t)
				const stderr = "fixture indexer reported a diagnostic"
				fakeIndexer(t, tc.tool, readGolden(t, tc.fixture).Indexer.Version,
					"printf '%s\\n' '"+stderr+"' >&2\nexit 3\n")
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				_, err := scip.Run(ctx, repo, tc.lang, nil)
				requireError(t, err, "indexer_failed", stderr)
			})

			t.Run("deadline", func(t *testing.T) {
				defer guard(t)
				fakeIndexer(t, tc.tool, readGolden(t, tc.fixture).Indexer.Version, "exec /bin/sleep 15\n")
				ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
				defer cancel()
				_, err := scip.Run(ctx, repo, tc.lang, nil)
				requireError(t, err, "timeout")
			})
		})
	}
}

func TestAC7_IndexerMetadataAndRunOutput(t *testing.T) {
	defer guard(t)
	for _, tc := range indexerFixtures {
		t.Run(tc.tool, func(t *testing.T) {
			defer guard(t)
			repo := copyRepo(t, tc.fixture, tc.files)
			want := readGolden(t, tc.fixture).Indexer
			var packages []string
			if tc.lang == scip.Go {
				packages = []string{"./chosen/..."}
				chosen := filepath.Join(repo, "chosen")
				if err := os.Mkdir(chosen, 0o700); err != nil {
					t.Fatal(err)
				}
				writeFile(t, filepath.Join(chosen, "chosen.go"), []byte("package chosen\n"), 0o600)
				t.Setenv("PURSER_SCIP_FIXTURE_PACKAGE", packages[0])
			} else {
				t.Setenv("PURSER_SCIP_FIXTURE_PACKAGE", "")
			}
			t.Setenv("PURSER_SCIP_FIXTURE_MANIFEST", tc.files[0])
			canned, err := filepath.Abs(filepath.Join("testdata", tc.fixture, "index.scip"))
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("PURSER_SCIP_FIXTURE_INDEX", canned)
			t.Setenv("TMPDIR", t.TempDir())
			fakeIndexer(t, tc.tool, want.Version, emitCannedIndex)

			tool, err := scip.Detect(tc.lang)
			if err != nil {
				t.Fatal(err)
			}
			assertIndexer(t, store.Indexer{Name: tool.Name, Version: tool.Version}, want)
			if tc.lang == scip.Go && !tool.SupportsPackageSet {
				t.Error("scip-go supports package patterns")
			}

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			indexPath, err := scip.Run(ctx, repo, tc.lang, packages)
			if err != nil {
				t.Fatal(err)
			}
			assertRunOutput(t, repo, indexPath, canned)
			_, got, err := scip.Load(indexPath, repo, nil)
			if err != nil {
				t.Fatal(err)
			}
			assertIndexer(t, got, want)
		})
	}
}

func TestRealIndexers(t *testing.T) {
	defer guard(t)
	for _, tc := range indexerFixtures {
		t.Run(tc.tool, func(t *testing.T) {
			defer guard(t)
			if _, err := exec.LookPath(tc.tool); err != nil {
				t.Skipf("%s is not installed", tc.tool)
			}
			repo := copyRepo(t, tc.fixture, tc.files)
			t.Setenv("TMPDIR", t.TempDir())
			tool, err := scip.Detect(tc.lang)
			if err != nil {
				t.Fatal(err)
			}
			if tool.Name != tc.tool || tool.Version == "" {
				t.Fatalf("unexpected tool metadata %+v", tool)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			indexPath, err := scip.Run(ctx, repo, tc.lang, nil)
			if err != nil {
				t.Fatal(err)
			}

			// Limit the smoke test to fixture sources. scip-go can include a
			// generated Go test harness outside the repository in a real run.
			only := make(map[string]bool)
			var wantFiles []string
			for _, name := range tc.files[1:] {
				switch filepath.Ext(name) {
				case ".go", ".ts":
					only[name] = true
					wantFiles = append(wantFiles, "file:"+name)
				}
			}
			batches, indexer, err := scip.Load(indexPath, repo, only)
			if err != nil {
				t.Fatal(err)
			}
			assertIndexer(t, indexer, store.Indexer{Name: tool.Name, Version: tool.Version})
			slices.Sort(wantFiles)
			if files := batchFiles(t, batches); !slices.Equal(files, wantFiles) {
				t.Fatalf("loaded %v, want %v", files, wantFiles)
			}
		})
	}
}

const emitCannedIndex = `
test -f "$PURSER_SCIP_FIXTURE_MANIFEST"
output=index.scip
found_package=no
while [ "$#" -gt 0 ]; do
    case "$1" in
        --output|-o)
            shift
            output="$1"
            ;;
        --output=*|-o=*)
            output="${1#*=}"
            ;;
        "$PURSER_SCIP_FIXTURE_PACKAGE")
            found_package=yes
            ;;
    esac
    shift
done
if [ -n "$PURSER_SCIP_FIXTURE_PACKAGE" ] && [ "$found_package" != yes ]; then
    printf '%s\n' 'requested package pattern is absent' >&2
    exit 4
fi
if [ "$output" = "-" ]; then
    /bin/cat "$PURSER_SCIP_FIXTURE_INDEX"
else
    /bin/cat "$PURSER_SCIP_FIXTURE_INDEX" > "$output"
fi
`

func fakeIndexer(t *testing.T, name, version, run string) {
	t.Helper()
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	script := "#!/bin/sh\nset -eu\ncase \"${1-}\" in\n" +
		"--version|-v) printf '%s\\n' '" + version + "'; exit 0 ;;\nesac\n" + run
	writeFile(t, filepath.Join(bin, name), []byte(script), 0o700)
}

func assertRunOutput(t *testing.T, repo, indexPath, canned string) {
	t.Helper()
	path, err := filepath.Abs(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(repo, path)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.IsLocal(rel) || filepath.Base(path) != "index.scip" {
		t.Errorf("Run output = %q, want index.scip in a temporary directory outside the repo", path)
	}
	if !bytes.Equal(readFile(t, path), readFile(t, canned)) {
		t.Error("Run output differs from the canned index")
	}
}

func assertMissingIndexer(t *testing.T, err error, tool string) {
	t.Helper()
	requireError(t, err, "indexer_missing", tool)
	message := strings.ToLower(err.Error())
	if !strings.Contains(message, "install") && !strings.Contains(message, "https://") {
		t.Errorf("missing install hint in %q", message)
	}
}

func requireError(t *testing.T, err error, details ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error containing %v", details)
	}
	for _, detail := range details {
		if !strings.Contains(err.Error(), detail) {
			t.Errorf("error %q is missing %q", err, detail)
		}
	}
}

func assertIndexer(t *testing.T, got, want store.Indexer) {
	t.Helper()
	if got != want {
		t.Errorf("indexer = %+v, want %+v", got, want)
	}
}

func copyRepo(t *testing.T, fixture string, files []string) string {
	t.Helper()
	repo := t.TempDir()
	for _, name := range files {
		data := readFile(t, filepath.Join("testdata", fixture, name))
		writeFile(t, filepath.Join(repo, name), data, 0o600)
	}
	return repo
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeFile(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
}
