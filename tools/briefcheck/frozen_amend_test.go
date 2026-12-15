package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A brief that names another package's frozen test by exact path in its own
// tests_frozen may amend it (P1-04e amends P1-03's fixture operator). A glob
// still does not: TestAC4_FrozenOtherPackageDiffAgainstMain covers that.
func TestFrozenExplicitAmendmentOfOtherPackageTest(t *testing.T) {
	defer guard(t)
	repo := setupFixtureRepo(t)

	brief := filepath.Join(repo, "docs", "packages", "P0-91.md")
	raw, err := os.ReadFile(brief)
	if err != nil {
		t.Fatal(err)
	}
	const old = "tests_frozen: [tools/p091/*_test.go]"
	if !strings.Contains(string(raw), old) {
		t.Fatalf("fixture P0-91.md lacks %q", old)
	}
	amended := strings.Replace(string(raw), old, "tests_frozen: [tools/p091/*_test.go, tools/p092/p092_test.go]", 1)
	if err := os.WriteFile(brief, []byte(amended), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "commit", "-am", "P0-91 amends P0-92's test")
	runGit(t, repo, "tag", "-d", "frozen/P0-91") // a tests branch precedes its freeze

	runGit(t, repo, "checkout", "-b", "tests/P0-91")
	if err := os.WriteFile(filepath.Join(repo, "tools", "p092", "p092_test.go"), []byte("package p092\n// amended\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "commit", "-am", "amend P0-92's frozen test")

	violations, err := Frozen(repo, "P0-91")
	if err != nil {
		t.Fatalf("Frozen failed: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("an explicitly named amendment was flagged: %v", violations)
	}
	violations, err = Scope(repo, "P0-91", "tests/P0-91")
	if err != nil || len(violations) != 0 {
		t.Fatalf("Scope = %v, %v; want the amendment inside the tests scope", violations, err)
	}
}
