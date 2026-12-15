package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A claude-code build is valid with Codex tests and review, and invalid when
// Claude would be its test author or reviewer.
func TestValidateClaudeCodeBuilder(t *testing.T) {
	defer guard(t)

	raw, err := os.ReadFile(testdataPath(t, filepath.Join("fixtures", "repo", "docs", "packages", "P0-91.md")))
	if err != nil {
		t.Fatal(err)
	}
	const rule = "a claude-code build needs a non-Claude test author and reviewer"
	for _, tc := range []struct {
		name, reviewer string
		wantRule       bool
	}{
		{"codex tests and review", "reviewer: codex", false},
		{"claude reviews", "reviewer: you", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			text := strings.Replace(string(raw), "builder: antigravity", "builder: claude-code", 1)
			text = strings.Replace(text, "reviewer: codex", tc.reviewer, 1)
			path := filepath.Join(t.TempDir(), "P0-91.md")
			if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			violations, err := ValidateBrief(path, []string{"P0-91"})
			if err != nil {
				t.Fatalf("ValidateBrief failed: %v", err)
			}
			got := false
			for _, v := range violations {
				if strings.Contains(v, "bad builder") {
					t.Fatalf("claude-code must be a valid builder: %v", violations)
				}
				got = got || strings.Contains(v, rule)
			}
			if got != tc.wantRule {
				t.Fatalf("rule reported = %v, want %v: %v", got, tc.wantRule, violations)
			}
		})
	}
}
