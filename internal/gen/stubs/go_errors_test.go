package stubs_test

import (
	"errors"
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
			if got.Detail == "" {
				t.Error("generation error has empty detail")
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
