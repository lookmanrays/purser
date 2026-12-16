package stubs_test

import (
	"errors"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lookmanrays/purser/internal/contract"
	"github.com/lookmanrays/purser/internal/gen/stubs"
)

func TestAC6_GoErrorCodes(t *testing.T) {
	defer guard(t)
	for _, code := range []string{
		"invalid_contract",
		"unsupported_kind",
		"invalid_package",
		"parse_error",
		"unsupported_declaration",
		"unresolved_import",
		"ambiguous_import",
	} {
		t.Run(code, func(t *testing.T) {
			defer guard(t)
			path := filepath.Join("testdata", "go", "errors", code+".yaml")
			input, loadErr := contract.Load(path)
			var schemaErr *contract.Error
			wantContract := path
			if code == "invalid_contract" {
				if !errors.As(loadErr, &schemaErr) || schemaErr.Key != "package" {
					t.Fatalf("fixture should fail schema validation on package: %v", loadErr)
				}
			} else {
				if loadErr != nil {
					t.Fatalf("fixture should reach the generator after validation: %v", loadErr)
				}
				wantContract = input.ID
			}

			files, err := stubs.Generate(path, stubs.Options{ModulePath: "example.com/shop"})
			got, ok := err.(*stubs.Error)
			if !ok || got == nil {
				t.Fatalf("Generate returned %T (%v), want *stubs.Error", err, err)
			}
			if got.Code != code || got.Contract != wantContract {
				t.Errorf("error code and contract = (%q, %q), want (%q, %q)", got.Code, got.Contract, code, wantContract)
			}
			if schemaErr != nil && !strings.Contains(got.Detail, schemaErr.Message) {
				t.Errorf("error detail %q does not carry loader message %q", got.Detail, schemaErr.Message)
			}
			if want := code + ": " + wantContract + ": " + got.Detail; got.Error() != want {
				t.Errorf("error string = %q, want %q", got.Error(), want)
			}
			if len(files) != 0 {
				t.Errorf("Generate returned %d files on %s, want none", len(files), code)
			}
		})
	}
}

func TestAC6_GoReservedBindings(t *testing.T) {
	defer guard(t)
	type collisionCase struct {
		name, source, binding string
		entries               []string
	}
	cases := []collisionCase{
		{
			name: "retained-stub-import", binding: "panic",
			source: "import panic \"io\"\nvar Input panic.Reader",
		},
		{
			name: "retained-skeleton-import", binding: "a0", entries: []string{"F"},
			source: "import a0 \"io\"\nfunc F(a0.Reader)",
		},
		{
			name: "noncanonical-testing-import", binding: "testing", entries: []string{"F"},
			source: "import testing \"io\"\nfunc F(testing.Reader)",
		},
		{
			name: "suffixed-test-name", binding: "TestF_2", entries: []string{"F", "F"},
			source: "func F()\nfunc TestF_2()",
		},
		{
			name: "first-collision", binding: "a12", entries: []string{"F"},
			source: "var panic = 1\nvar examples = 1\nvar a12 = 1\nfunc F()",
		},
		{
			name: "first-collision-reordered", binding: "a12", entries: []string{"F"},
			source: "var a12 = 1\nvar examples = 1\nvar panic = 1\nfunc F()",
		},
	}
	for _, binding := range []string{"unimplementedCart", "panic", "nil", "false", "new"} {
		cases = append(cases, collisionCase{
			name: "stub-package-" + binding, binding: binding, source: "var " + binding + " = 1",
		})
	}
	for _, binding := range []string{"true", "string", "any", "testing", "t", "examples", "ex", "recv", "a12", "TestF"} {
		cases = append(cases, collisionCase{
			name: "skeleton-package-" + binding, binding: binding, entries: []string{"F"},
			source: "var " + binding + " = 1\nfunc F()",
		})
	}
	for _, binding := range []string{"unimplementedCart", "nil", "false", "new"} {
		cases = append(cases,
			collisionCase{
				name: "function-type-parameter-" + binding, binding: binding, entries: []string{"F"},
				source: "func F[" + binding + " any]() " + binding,
			},
			collisionCase{
				name: "receiver-type-parameter-" + binding, binding: binding, entries: []string{"Box.F"},
				source: "type Box[T any] struct{}\nfunc (Box[" + binding + "]) F() " + binding,
			},
		)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			path := writeGoProbe(t, tc.source, tc.entries...)
			c, err := contract.Load(path)
			if err != nil {
				t.Fatalf("collision fixture should reach the generator after validation: %v", err)
			}
			parseGo(t, token.NewFileSet(), path, []byte("package cart\n"+tc.source))

			files, err := stubs.Generate(path, stubs.Options{ModulePath: goProbeModule})
			if len(files) != 0 {
				t.Errorf("Generate returned %d files for binding %q, want none", len(files), tc.binding)
			}
			got, ok := err.(*stubs.Error)
			if !ok || got == nil {
				t.Fatalf("Generate returned %T (%v), want *stubs.Error", err, err)
			}
			want := stubs.Error{
				Code: "unsupported_declaration", Contract: c.ID, Detail: "Go binding collision: " + tc.binding,
			}
			if *got != want {
				t.Errorf("generation error = %#v, want %#v", *got, want)
			}
			if wantText := want.Code + ": " + want.Contract + ": " + want.Detail; got.Error() != wantText {
				t.Errorf("error string = %q, want %q", got.Error(), wantText)
			}
		})
	}
}
