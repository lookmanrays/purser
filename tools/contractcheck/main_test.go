package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lookmanrays/purser/internal/contract"
)

func TestContractCheckRepoContracts(t *testing.T) {
	var stderr bytes.Buffer
	code := run(nil, &stderr)
	if code != 0 {
		t.Fatalf("run(nil) = %d, want 0\nstderr:\n%s", code, stderr.String())
	}
}

func TestContractCheckDraftAndInvalid(t *testing.T) {
	dir := t.TempDir()
	draft := filepath.Join(dir, "sample.draft.yaml")
	if err := os.WriteFile(draft, []byte("not: a contract"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run([]string{dir}, &stderr); code != 0 {
		t.Fatalf("draft file in dir should be skipped, got %d: %s", code, stderr.String())
	}
	if code := run([]string{draft}, &stderr); code != 0 {
		t.Fatalf("explicit draft file should be skipped, got %d: %s", code, stderr.String())
	}

	invalid := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(invalid, []byte("kind: unknown\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if code := run([]string{invalid}, &stderr); code != 1 {
		t.Fatalf("invalid contract = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "error:") {
		t.Fatalf("expected error output, got %q", stderr.String())
	}

	stderr.Reset()
	if code := run([]string{filepath.Join(dir, "missing.yaml")}, &stderr); code != 1 {
		t.Fatalf("missing file = %d, want 1", code)
	}
}

func TestContractCheckDepguard(t *testing.T) {
	var stderr bytes.Buffer
	if code := run([]string{filepath.Join("..", "..", "contracts", "kernel", "codec.yaml")}, &stderr); code != 0 {
		t.Fatalf("codec.yaml = %d, want 0: %s", code, stderr.String())
	}
	if strings.Contains(strings.ToLower(stderr.String()), "warn") {
		t.Fatalf("unexpected warning for codec.yaml: %s", stderr.String())
	}

	stderr.Reset()
	if code := run([]string{filepath.Join("..", "..", "contracts", "kernel", "ops-work.yaml")}, &stderr); code != 0 {
		t.Fatalf("ops-work.yaml = %d, want 0: %s", code, stderr.String())
	}
	if !strings.Contains(strings.ToLower(stderr.String()), "warn") {
		t.Fatalf("expected warning for ops-work.yaml, got %q", stderr.String())
	}

	stderr.Reset()
	if code := run([]string{filepath.Join("..", "..", "internal", "contract", "testdata", "depguard-forbidden.yaml")}, &stderr); code != 1 {
		t.Fatalf("depguard-forbidden.yaml = %d, want 1: %s", code, stderr.String())
	}
}

func TestContractNegativeSpace(t *testing.T) {
	base := "contract: demo.test\nkind: data\nversion: 1\nstatus: draft\nowner: P0-04\nsummary: Demo.\ndata:\n  - {name: id, type: string, required: true}\n"
	tests := []struct {
		name    string
		yaml    string
		wantKey string
	}{
		{"empty", "", ""},
		{"list_root", "- a\n- b\n", ""},
		{"trailing_doc", base + "---\ncontract: extra\n", ""},
		{"duplicate_key", base + "owner: P0-05\n", ""},
		{"non_string_key", base + "errors:\n  1: bad\n", "errors"},
		{"blank_owner", strings.Replace(base, "owner: P0-04", "owner: \"   \"", 1), "owner"},
		{"zero_version", strings.Replace(base, "version: 1", "version: 0", 1), "version"},
		{"float_version", strings.Replace(base, "version: 1", "version: 1.5", 1), "version"},
		{"unknown_key", base + "extra_key: 1\n", "extra_key"},
		{"camel_error_map", base + "errors:\n  badCode: nope\n", "errors.badCode"},
		{"empty_data", strings.Replace(base, "  - {name: id, type: string, required: true}\n", "  []\n", 1), "data"},
		{"endpoint_missing_responses", "contract: api.x\nkind: endpoint\nversion: 1\nstatus: draft\nowner: P0-04\nsummary: Demo.\nrequest: {}\n", "responses"},
		{"ui_missing_states", "contract: ui.x\nkind: ui\nversion: 1\nstatus: draft\nowner: P0-04\nsummary: Demo.\n", "states"},
	}
	dir := t.TempDir()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := filepath.Join(dir, tt.name+".yaml")
			if err := os.WriteFile(p, []byte(tt.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := contract.Load(p)
			var cerr *contract.Error
			if !errors.As(err, &cerr) {
				t.Fatalf("Load(%s) err = %T (%v), want *contract.Error", tt.name, err, err)
			}
			if cerr.Error() == "" {
				t.Fatal("Error() returned empty string")
			}
			if tt.wantKey != "" && cerr.Key != tt.wantKey {
				t.Fatalf("Load(%s) Key = %q, want %q (err: %v)", tt.name, cerr.Key, tt.wantKey, cerr)
			}
		})
	}
}
