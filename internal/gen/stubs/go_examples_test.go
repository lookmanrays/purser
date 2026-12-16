package stubs_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/lookmanrays/purser/internal/contract"
	"github.com/lookmanrays/purser/internal/gen/stubs"
)

type goExample struct {
	name       string
	modulePath string
}

func (ex goExample) fixturePath(name string) string {
	return filepath.Join("testdata", "go", ex.name, name)
}

var (
	billingExample = goExample{name: "billing", modulePath: "example.com/app"}
	cartExample    = goExample{name: "cart", modulePath: "example.com/shop"}
)

func guard(t *testing.T) {
	if r := recover(); r != nil {
		t.Fatalf("panic: %v", r)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func digestFile(t *testing.T, path string) string {
	t.Helper()
	digest, err := contract.Digest(path)
	if err != nil {
		t.Fatal(err)
	}
	return digest
}

func generate(t *testing.T, path, modulePath string) []stubs.File {
	t.Helper()
	files, err := stubs.Generate(path, stubs.Options{ModulePath: modulePath})
	if err != nil {
		t.Fatalf("Generate(%s): %v", path, err)
	}
	return files
}

type goldenFile struct {
	path  string
	owner stubs.Owner
}

func assertGolden(t *testing.T, ex goExample, want []goldenFile) {
	t.Helper()
	path := ex.fixturePath("contract.yaml")
	digest := digestFile(t, path)
	files := generate(t, path, ex.modulePath)
	if len(files) != len(want) {
		t.Fatalf("Generate(%s) gave %d files, want %d", path, len(files), len(want))
	}
	for i, expected := range want {
		got := files[i]
		if got.Path != expected.path || got.Owner != expected.owner {
			t.Errorf("file %d metadata = (%q, %q), want (%q, %q)", i, got.Path, got.Owner, expected.path, expected.owner)
		}
		golden := readFile(t, ex.fixturePath(filepath.Base(expected.path)+".golden"))
		golden = bytes.ReplaceAll(golden, []byte("<digest>"), []byte(digest))
		if !bytes.Equal(got.Data, golden) {
			t.Errorf("%s bytes differ\ngot:\n%s\nwant:\n%s", expected.path, got.Data, golden)
		}
	}
}

func TestAC1_BillingGoGolden(t *testing.T) {
	defer guard(t)
	original := readFile(t, "../../contract/testdata/billing-apply-credit.yaml")
	if !bytes.Equal(readFile(t, billingExample.fixturePath("contract.yaml")), original) {
		t.Fatal("billing example input differs from the original contract fixture")
	}
	assertGolden(t, billingExample, []goldenFile{
		{"internal/billing/apply_credit_test.go", stubs.Author},
		{"internal/billing/zz_stub_apply_credit.go", stubs.Generated},
	})
}

func TestAC2_CartGoGolden(t *testing.T) {
	defer guard(t)
	assertGolden(t, cartExample, []goldenFile{
		{".purser/rules/shop.cart.depguard.yml", stubs.Generated},
		{"internal/shop/cart/cart_test.go", stubs.Author},
		{"internal/shop/cart/zz_stub.go", stubs.Generated},
	})
}

func TestAC3_GoExamplesVetAndFail(t *testing.T) {
	defer guard(t)
	type expectedFailure struct {
		test    string
		message string
		panics  bool
	}
	for _, tc := range []struct {
		example goExample
		pkg     string
		support string
		source  string
		tests   []expectedFailure
	}{
		{
			example: billingExample,
			pkg:     "./internal/billing",
			support: "internal/billing/types.go",
			source:  "package billing\n\ntype Invoice struct{}\ntype Credit struct{}\n",
			tests:   []expectedFailure{{"TestApplyCredit", "unimplemented: billing.ApplyCredit", true}},
		},
		{
			example: cartExample,
			pkg:     "./internal/shop/cart",
			support: "internal/shop/money/amount.go",
			source:  "package money\n\ntype Amount int64\n",
			tests: []expectedFailure{
				{"TestCart_Total", "unimplemented: shop.cart", true},
				{"TestCheckout", "unimplemented: shop.cart checkout", false},
			},
		},
		{
			example: goExample{name: "private_receiver", modulePath: "example.com/shop"},
			pkg:     "./internal/shop/cart",
			tests:   []expectedFailure{{"Test_goSource_declarationText", "unimplemented: shop.cart", true}},
		},
	} {
		t.Run(tc.example.name, func(t *testing.T) {
			defer guard(t)
			files := generate(t, tc.example.fixturePath("contract.yaml"), tc.example.modulePath)
			root := t.TempDir()
			writeFile(t, filepath.Join(root, "go.mod"), []byte("module "+tc.example.modulePath+"\n\ngo 1.18\n"))
			if tc.support != "" {
				writeFile(t, filepath.Join(root, tc.support), []byte(tc.source))
			}
			for _, file := range files {
				if filepath.Ext(file.Path) != ".go" {
					continue
				}
				local, err := filepath.Localize(file.Path)
				if err != nil {
					t.Fatalf("nonlocal generated path %q: %v", file.Path, err)
				}
				writeFile(t, filepath.Join(root, local), file.Data)
			}
			if output, err := runGo(t, root, "vet", "./..."); err != nil {
				t.Fatalf("go vet: %v\n%s", err, output)
			}
			for _, failure := range tc.tests {
				t.Run(failure.test, func(t *testing.T) {
					defer guard(t)
					output, err := runGo(t, root, "test", "-count=1", "-run", "^"+failure.test+"$", tc.pkg)
					var exit *exec.ExitError
					if !errors.As(err, &exit) || exit.ExitCode() != 1 {
						t.Fatalf("go test exit = %v, want exit 1\n%s", err, output)
					}
					panicLine := "panic: " + failure.message
					if !strings.Contains(output, "--- FAIL: "+failure.test+" (") ||
						!strings.Contains(output, failure.message) ||
						strings.Contains(output, panicLine) != failure.panics {
						t.Fatalf("want %s to fail with %q (panic=%t)\n%s", failure.test, failure.message, failure.panics, output)
					}
				})
			}
		})
	}
}

func runGo(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "GO111MODULE=on", "GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off")
	output, err := cmd.CombinedOutput()
	return string(output), err
}

func TestAC5_GoOutputStableAndDigestBound(t *testing.T) {
	defer guard(t)
	for _, ex := range []goExample{billingExample, cartExample} {
		t.Run(ex.name, func(t *testing.T) {
			defer guard(t)
			original := readFile(t, ex.fixturePath("contract.yaml"))
			changed := bytes.Replace(original, []byte("summary: A"), []byte("summary: a"), 1)
			if bytes.Equal(original, changed) {
				t.Fatal("fixture is missing the summary byte to change")
			}

			root := t.TempDir()
			t.Chdir(root)
			path := filepath.Join(root, "contract.yaml")
			writeFile(t, path, original)
			c, err := contract.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			before := digestFile(t, path)
			first := slices.Clone(generate(t, path, ex.modulePath))
			wantCount := 2
			if c.Kind == "module" {
				wantCount = 3
			}
			if len(first) != wantCount {
				t.Fatalf("Generate returned %d files, want %d", len(first), wantCount)
			}
			for i, file := range first {
				first[i].Data = bytes.Clone(file.Data)
				assertHeader(t, file, c, before)
			}
			repeat := generate(t, path, ex.modulePath)
			if !reflect.DeepEqual(repeat, first) {
				t.Fatal("repeated generation changed the output")
			}
			assertOnlyInput(t, root, path, original)

			writeFile(t, path, changed)
			after := digestFile(t, path)
			if before == after {
				t.Fatal("changing one input byte should change its digest")
			}
			regenerated := generate(t, path, ex.modulePath)
			if len(regenerated) != len(first) {
				t.Fatalf("summary change yielded %d files, want %d", len(regenerated), len(first))
			}
			for i, file := range regenerated {
				if file.Path != first[i].Path || file.Owner != first[i].Owner {
					t.Errorf("summary change altered file metadata: (%q, %q)", file.Path, file.Owner)
				}
				assertHeader(t, file, c, after)
			}
			assertOnlyInput(t, root, path, changed)
		})
	}
}

func assertOnlyInput(t *testing.T, root, path string, want []byte) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Fatalf("Generate changed the fixture directory: %v", entries)
	}
	if !bytes.Equal(readFile(t, path), want) {
		t.Fatal("Generate changed its input file")
	}
}
