package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// widenOtherGlob makes P0-92's tests_frozen also claim P0-91's test directory on
// main, as an early brief's wildcard glob does for a later package's new tests.
func widenOtherGlob(t *testing.T, repo string) {
	t.Helper()
	path := filepath.Join(repo, "docs", "packages", "P0-92.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const old = "tests_frozen: [tools/p092/*_test.go]"
	if !strings.Contains(string(raw), old) {
		t.Fatalf("fixture P0-92.md lacks %q", old)
	}
	widened := strings.Replace(string(raw), old, "tests_frozen: [tools/p092/*_test.go, tools/p091/*_test.go]", 1)
	if err := os.WriteFile(path, []byte(widened), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "widen P0-92 tests_frozen")
}

// freezeWith commits files under P0-91's tests on a tests branch, moves
// frozen/P0-91 there and starts build/P0-91 from the tag with an implementation.
func freezeWith(t *testing.T, repo string, files map[string]string) {
	t.Helper()
	runGit(t, repo, "checkout", "-b", "tests/P0-91")
	for rel, body := range files {
		if err := os.WriteFile(filepath.Join(repo, rel), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "P0-91 frozen tests")
	runGit(t, repo, "tag", "-f", "frozen/P0-91")
	runGit(t, repo, "checkout", "-b", "build/P0-91", "frozen/P0-91")
	if err := os.WriteFile(filepath.Join(repo, "tools", "p091", "impl.go"), []byte("package p091\nfunc Real() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "P0-91 implementation")
}

func TestFrozenOwnNewTestUnderOtherGlobPasses(t *testing.T) {
	defer guard(t)
	repo := setupFixtureRepo(t)
	widenOtherGlob(t, repo)
	freezeWith(t, repo, map[string]string{"tools/p091/extra_test.go": "package p091\n"})

	violations, err := Frozen(repo, "P0-91")
	if err != nil {
		t.Fatalf("Frozen failed: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("a new test under the package's own tests_frozen was flagged: %v", violations)
	}
}

func TestFrozenExistingFileUnderOtherGlobStillFlagged(t *testing.T) {
	defer guard(t)
	repo := setupFixtureRepo(t)
	widenOtherGlob(t, repo)
	freezeWith(t, repo, map[string]string{"tools/p091/p091_test.go": "package p091\n// changed after main\n"})

	violations, err := Frozen(repo, "P0-91")
	if err != nil {
		t.Fatalf("Frozen failed: %v", err)
	}
	found := false
	for _, v := range violations {
		if strings.Contains(v, "(P0-92)") && strings.Contains(v, "p091_test.go") {
			found = true
		}
	}
	if !found {
		t.Fatalf("a changed file that exists on main and is claimed by P0-92 was not flagged: %v", violations)
	}
}
