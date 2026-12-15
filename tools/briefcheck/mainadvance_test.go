package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Main keeps moving after a branch last merged it. Files main changes then,
// including ones the branch inherited from an earlier merge, are not the
// branch's changes (#117 and #115 failed scope on docs-only advances of main).
func TestChecksIgnoreMainAdvancesAfterLastMerge(t *testing.T) {
	defer guard(t)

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
	advanceMain := func(n string) {
		t.Helper()
		runGit(t, repo, "checkout", "main")
		write("docs/notes.md", "notes "+n+"\n")
		write("contracts/test/module.yaml", "contract: test/module\nkind: module\nversion: \""+n+"\"\n")
		write("tools/p092/p092_test.go", "package p092\n\n// main advance "+n+"\n")
		runGit(t, repo, "add", "-A")
		runGit(t, repo, "commit", "-m", "main advance "+n)
	}
	check := func(branch, id string) []string {
		t.Helper()
		var all []string
		for _, f := range []func() ([]string, error){
			func() ([]string, error) { return Scope(repo, id, branch) },
			func() ([]string, error) { return Frozen(repo, id) },
			func() ([]string, error) { return Contracts(repo, id, branch) },
		} {
			v, err := f()
			if err != nil {
				t.Fatalf("%s: %v", branch, err)
			}
			all = append(all, v...)
		}
		return all
	}

	advanceMain("2")
	runGit(t, repo, "checkout", "-b", "build/P0-91", "frozen/P0-91")
	runGit(t, repo, "merge", "--no-edit", "main")
	write("tools/p091/impl.go", "package p091\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "build change in scope")
	runGit(t, repo, "checkout", "-b", "tests/P0-92", "main")
	write("tools/p092/more_test.go", "package p092\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-m", "tests change in scope")

	advanceMain("3")
	runGit(t, repo, "checkout", "build/P0-91")
	if v := check("build/P0-91", "P0-91"); len(v) != 0 {
		t.Fatalf("build branch blamed for main's later changes: %v", v)
	}
	runGit(t, repo, "checkout", "tests/P0-92")
	if v := check("tests/P0-92", "P0-92"); len(v) != 0 {
		t.Fatalf("tests branch blamed for main's later changes: %v", v)
	}

	runGit(t, repo, "checkout", "build/P0-91")
	write("docs/notes.md", "edited by the build\n")
	runGit(t, repo, "commit", "-am", "build edits a file outside its scope")
	if v, err := Scope(repo, "P0-91", "build/P0-91"); err != nil || len(v) != 1 || v[0] != "path outside scope.write: docs/notes.md" {
		t.Fatalf("Scope = %v, %v; want the build's own out-of-scope edit", v, err)
	}
}
