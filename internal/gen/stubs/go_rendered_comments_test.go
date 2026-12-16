package stubs_test

import (
	"bytes"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/lookmanrays/purser/internal/contract"
	"github.com/lookmanrays/purser/internal/gen/stubs"
)

const goProbeModule = "example.com/shop"

func writeGoProbe(t *testing.T, declarations string, entries ...string) string {
	t.Helper()
	var yaml strings.Builder
	yaml.WriteString(`contract: shop.cart
kind: module
version: 2
status: draft
package: internal/shop/cart
layer: adapter
allowed_imports: []
owner: P9-03
summary: A Go generator probe.
interface:
  go: `)
	yaml.WriteString(strconv.Quote(declarations))
	yaml.WriteByte('\n')
	if len(entries) != 0 {
		yaml.WriteString("functions:\n")
		for _, entry := range entries {
			fmt.Fprintf(&yaml, "  - name: %s\n    examples:\n      - {given: {}, then: {}}\n", strconv.Quote(entry))
		}
	}
	path := filepath.Join(t.TempDir(), "contract.yaml")
	writeFile(t, path, []byte(yaml.String()))
	return path
}

func TestAC5_RenderedGoComments(t *testing.T) {
	defer guard(t)
	const stubPath = "internal/shop/cart/zz_stub.go"
	fixtures := filepath.Join("testdata", "go", "comments")
	source := string(readFile(t, filepath.Join(fixtures, "declarations.txt")))
	golden := readFile(t, filepath.Join(fixtures, "zz_stub.go.golden"))
	for _, tc := range []struct {
		name, eol string
	}{
		{"LF", "\n"},
		{"CRLF", "\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			declarations := strings.ReplaceAll(source, "\n", tc.eol)
			path := writeGoProbe(t, declarations)
			c, err := contract.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := c.Fields["interface"].(map[string]any)["go"]; got != declarations {
				t.Fatalf("contract loader changed %s declaration bytes", tc.name)
			}
			want := bytes.ReplaceAll(golden, []byte("<digest>"), []byte(digestFile(t, path)))
			files := generate(t, path, goProbeModule)
			i := slices.IndexFunc(files, func(f stubs.File) bool { return f.Path == stubPath })
			if i < 0 {
				t.Fatalf("Generate did not return %s", stubPath)
			}
			got := files[i]
			if got.Owner != stubs.Generated {
				t.Errorf("%s owner = %q, want %q", stubPath, got.Owner, stubs.Generated)
			}
			if !bytes.Equal(got.Data, want) {
				t.Errorf("%s rendered stub differs\ngot:\n%s\nwant:\n%s", tc.name, got.Data, want)
			}
		})
	}
}
