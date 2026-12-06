package contract_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lookmanrays/purser/internal/contract"
	"gopkg.in/yaml.v3"
)

func guard(t *testing.T) {
	if r := recover(); r != nil {
		t.Fatalf("panic: %v", r)
	}
}

func TestAC1_KernelAndGraphContractsValidate(t *testing.T) {
	defer guard(t)
	for _, dir := range []string{"kernel", "graph"} {
		paths, err := filepath.Glob(filepath.Join("..", "..", "contracts", dir, "*.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, path := range paths {
			if strings.HasSuffix(path, ".draft.yaml") {
				continue
			}
			count++
			t.Run(dir+"/"+filepath.Base(path), func(t *testing.T) {
				defer guard(t)
				loadContract(t, path)
			})
		}
		if count == 0 {
			t.Fatalf("no contracts found in contracts/%s", dir)
		}
	}
}

func TestAC2_BillingApplyCreditExample(t *testing.T) {
	defer guard(t)
	path := filepath.Join("testdata", "billing-apply-credit.yaml")
	got := loadContract(t, path)
	if got.ID != "billing.ApplyCredit" || got.Kind != "function" || got.Version != 1 ||
		got.Status != "draft" || got.Owner != "P9-01" {
		t.Fatalf("Load(%q) header = {ID:%q Kind:%q Version:%d Status:%q Owner:%q}", path,
			got.ID, got.Kind, got.Version, got.Status, got.Owner)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := yaml.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	// Compare the document contents without requiring a particular Go integer type.
	wantJSON, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	gotJSON, err := json.Marshal(got.Fields)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Fatalf("Load(%q).Fields = %s, want %s", path, gotJSON, wantJSON)
	}
}

func TestAC3_ValidationReportsOffendingKey(t *testing.T) {
	defer guard(t)
	tests := []struct {
		fixture string
		key     string
	}{
		{"unknown-kind.yaml", "kind"},
		{"missing-owner.yaml", "owner"},
		{"missing-examples-and-vectors.yaml", "functions[0].examples"},
		{"camel-case-error.yaml", "functions[0].errors[0]"},
		{"missing-layer.yaml", "layer"},
	}
	for _, tt := range tests {
		t.Run(tt.fixture, func(t *testing.T) {
			defer guard(t)
			path := filepath.Join("testdata", tt.fixture)
			_, err := contract.Load(path)
			var validationErr *contract.Error
			if !errors.As(err, &validationErr) {
				t.Fatalf("Load(%q) error = %T, want *contract.Error", path, err)
			}
			if validationErr.Key != tt.key {
				t.Errorf("Load(%q) error key = %q, want %q", path, validationErr.Key, tt.key)
			}
		})
	}

	t.Run("vector reference without examples", func(t *testing.T) {
		defer guard(t)
		loadContract(t, filepath.Join("testdata", "function-with-vector.yaml"))
	})
}

func TestAC4_DigestUsesExactFileBytes(t *testing.T) {
	defer guard(t)
	data, err := os.ReadFile(filepath.Join("testdata", "billing-apply-credit.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "contract.yaml")
	write := func() {
		t.Helper()
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check := func() string {
		t.Helper()
		digest, err := contract.Digest(path)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		if want := hex.EncodeToString(sum[:]); digest != want {
			t.Fatalf("Digest(%q) = %q, want %q", path, digest, want)
		}
		return digest
	}

	write()
	first := check()
	check()

	// Replacing the final newline with a space changes one byte of YAML whitespace.
	data[len(data)-1] = ' '
	write()
	if check() == first {
		t.Fatal("Digest stayed the same after changing one byte")
	}
}

func TestAC5_ContractcheckDepguardExitAndWarning(t *testing.T) {
	defer guard(t)
	root := filepath.Join("..", "..")
	forbidden := filepath.Join("internal", "contract", "testdata", "depguard-forbidden.yaml")
	// Schema validation must accept the fixture so depguard is the reason for rejection.
	loadContract(t, filepath.Join(root, forbidden))

	executable := filepath.Join(t.TempDir(), "contractcheck")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", executable, "./tools/contractcheck")
	build.Dir = root
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build contractcheck: %v\n%s", err, output)
	}
	tests := []struct {
		name        string
		path        string
		exitCode    int
		wantWarning bool
	}{
		{"import forbidden by depguard", forbidden, 1, false},
		{"depguard permits more imports", filepath.Join("contracts", "kernel", "ops-work.yaml"), 0, true},
		{"internal import lists agree", filepath.Join("contracts", "kernel", "codec.yaml"), 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer guard(t)
			cmd := exec.CommandContext(t.Context(), executable, tt.path)
			cmd.Dir = root
			output, err := cmd.CombinedOutput()
			code := 0
			if err != nil {
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) {
					t.Fatalf("run contractcheck: %v\n%s", err, output)
				}
				code = exitErr.ExitCode()
			}
			if code != tt.exitCode {
				t.Fatalf("contractcheck %s exited %d, want %d\n%s", tt.path, code, tt.exitCode, output)
			}
			if code == 0 && strings.Contains(strings.ToLower(string(output)), "warn") != tt.wantWarning {
				t.Errorf("contractcheck %s warning wanted = %v\n%s", tt.path, tt.wantWarning, output)
			}
		})
	}
}

func loadContract(t *testing.T, path string) *contract.Contract {
	t.Helper()
	got, err := contract.Load(path)
	if err != nil {
		t.Fatalf("Load(%q): %v", path, err)
	}
	if got == nil {
		t.Fatalf("Load(%q) returned a nil contract", path)
	}
	return got
}
