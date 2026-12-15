package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setupAmendment commits an ancestor test file on main, then branches
// tests/P0-93 whose brief amends that file by exact path. ancestor is the
// branch's version of the ancestor test; newTests go in new_test.go.
func setupAmendment(t *testing.T, ancestor, newTests string) string {
	t.Helper()
	repo := setupFixtureRepo(t)
	write := func(rel, body string) {
		t.Helper()
		path := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	brief, err := os.ReadFile(filepath.Join(repo, "docs", "packages", "P0-91.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(brief), "id: P0-91", "id: P0-93", 1)
	text = strings.Replace(text, "tests_frozen: [tools/p091/*_test.go]", "tests_frozen: [tools/p091/new_test.go, tools/p091/p091_test.go]", 1)
	text = strings.Replace(text, "- AC-1 First criterion.\n- AC-2 Second criterion.\n", "- AC-1 New behaviour.\n- AC-2 (baseline) The amended ancestor still passes.\n", 1)
	write("docs/packages/P0-93.md", text)
	write("tools/p091/p091_test.go", "package p091\n\nimport \"testing\"\n\nfunc TestAC10_AncestorPasses(t *testing.T) {}\n\nfunc TestAC1_AncestorAlsoPasses(t *testing.T) {}\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "ancestor tests on main")
	runGit(t, repo, "checkout", "-b", "tests/P0-93")
	write("tools/p091/p091_test.go", ancestor)
	write("tools/p091/new_test.go", "package p091\n\nimport \"testing\"\n\n"+newTests)
	return repo
}

const amendedAncestor = "package p091\n\nimport \"testing\"\n\n// amended by P0-93\nfunc TestAC10_AncestorPasses(t *testing.T) {}\n\nfunc TestAC1_AncestorAlsoPasses(t *testing.T) {}\n"

// P1-04e amends P1-03's ac10_test.go: the inherited TestAC10_ passes and must
// neither be required to fail nor cover the brief's AC-1 by number.
func TestRedAmendedFileInheritedTests(t *testing.T) {
	defer guard(t)

	repo := setupAmendment(t, amendedAncestor,
		"func TestAC1_NewBehaviour(t *testing.T) { t.Fatal(\"not built\") }\n\nfunc TestAC2_AncestorStillPasses(t *testing.T) {}\n")
	if err := Red(repo, "P0-93"); err != nil {
		t.Fatalf("inherited passing tests in an amended file must not fail red: %v", err)
	}

	repo = setupAmendment(t, amendedAncestor, "func TestAC2_AncestorStillPasses(t *testing.T) {}\n")
	if err := Red(repo, "P0-93"); err == nil || !strings.Contains(err.Error(), "missing TestAC1_") {
		t.Fatalf("an inherited TestAC1_ must not cover the brief's AC-1, got %v", err)
	}

	broken := strings.Replace(amendedAncestor, "func TestAC10_AncestorPasses(t *testing.T) {}", "func TestAC10_AncestorPasses(t *testing.T) { t.Fatal(\"broken\") }", 1)
	repo = setupAmendment(t, broken,
		"func TestAC1_NewBehaviour(t *testing.T) { t.Fatal(\"not built\") }\n\nfunc TestAC2_AncestorStillPasses(t *testing.T) {}\n")
	if err := Red(repo, "P0-93"); err == nil || !strings.Contains(err.Error(), "inherited test TestAC10_AncestorPasses") {
		t.Fatalf("a broken inherited test must be reported, got %v", err)
	}
}
