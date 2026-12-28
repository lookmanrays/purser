package stubs

import (
	"errors"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func execCommandGo(t *testing.T, dir string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "GO111MODULE=on", "GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off")
	return cmd
}

func writeTempContract(t *testing.T, yamlBody string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "contract.yaml")
	if err := os.WriteFile(p, []byte(yamlBody), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNameConversions(t *testing.T) {
	cases := []struct {
		in, snake, kebab, pascal string
	}{
		{"ApplyCredit", "apply_credit", "apply-credit", "ApplyCredit"},
		{"HTTPServer", "http_server", "http-server", "HttpServer"},
		{"v2API", "v2_api", "v2-api", "V2Api"},
		{"work.spec", "work_spec", "work-spec", "WorkSpec"},
		{"foo-bar_baz", "foo_bar_baz", "foo-bar-baz", "FooBarBaz"},
	}
	for _, tc := range cases {
		if got := toSnake(tc.in); got != tc.snake {
			t.Errorf("toSnake(%q) = %q, want %q", tc.in, got, tc.snake)
		}
		if got := toKebab(tc.in); got != tc.kebab {
			t.Errorf("toKebab(%q) = %q, want %q", tc.in, got, tc.kebab)
		}
		if got := toPascal(tc.in); got != tc.pascal {
			t.Errorf("toPascal(%q) = %q, want %q", tc.in, got, tc.pascal)
		}
	}
	if got := contractBase("work.spec"); got != "spec" {
		t.Errorf("contractBase = %q, want spec", got)
	}
}

func TestRenderGoValue(t *testing.T) {
	got := renderGoValue(map[string]any{
		"b": true,
		"f": 1.5,
		"i": -7,
		"l": []any{nil, "hi\n", int64(42), uint64(99)},
		"a": false,
	})
	want := `map[string]any{"a": false, "b": true, "f": 1.5, "i": -7, "l": []any{nil, "hi\n", 42, 99}}`
	if got != want {
		t.Errorf("renderGoValue = %s\nwant %s", got, want)
	}
}

func TestGoEdgeCasesAndZeroValues(t *testing.T) {
	yamlBody := `contract: edge.kit
kind: module
version: 1
status: draft
package: internal/edge/kit
layer: adapter
allowed_imports: [internal/edge/dep]
owner: P9-99
summary: Exercises zero values, generics, variadics, aliases, doc comments, and deduped tests.
vectors: [testdata/vec1.json]
interface:
  go: |
    import (
        alias "example.com/third/pkg"
        "net/http"
    )

    // Box is generic.
    type Box[T any] struct{ V T } // trailing comment

    type Thing struct{}

    var ErrOne = errors.New("one")
    var ErrRef = ErrOne.Error

    // ZeroAll returns every zero-value class.
    //
    // Second paragraph.
    func ZeroAll(a, b string, xs ...dep.Item) (e error, x any, p *Thing, sl []byte, arr [4]byte, mp map[string]int, ch chan int, fn func(), iface interface{}, s string, ok bool, n int, f float64, c complex128, ext alias.Val, req *http.Request)
    func VoidNoArgs()
    func SingleNamed() (err error)
    func GenericFn[T any](v T) T
    func (b *Box[T]) Get() T
    func (t Thing) ValMethod(int)
functions:
  - name: ZeroAll
    pre: ["len(xs) > 0"]
    post: ["e == nil"]
    errors: [bad_input]
    examples:
      - {vector: "v1.json"}
  - name: VoidNoArgs
    examples:
      - {given: null, then: true}
  - name: GenericFn
    examples:
      - {given: 1, then: 1}
  - name: Box.Get
    post: ["returns V"]
    examples:
      - {given: {}, then: {}}
  - name: Thing.ValMethod
    examples:
      - {given: 1, then: null}
  - name: foo.bar
    examples:
      - {given: 1, then: 2}
  - name: foo_bar
    examples:
      - {given: 3, then: 4}
  - name: foo-bar
    examples:
      - {given: 5, then: 6}
`
	p := writeTempContract(t, yamlBody)
	files, err := Generate(p, Options{ModulePath: "example.com/mod"})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if len(files) != 3 {
		t.Fatalf("got %d files, want 3", len(files))
	}
	stubSrc := string(files[2].Data)
	testSrc := string(files[1].Data)

	// Both generated Go files must parse cleanly.
	fset := token.NewFileSet()
	if _, err := parser.ParseFile(fset, files[2].Path, stubSrc, parser.ParseComments); err != nil {
		t.Fatalf("stub parse failed: %v\n%s", err, stubSrc)
	}
	if _, err := parser.ParseFile(fset, files[1].Path, testSrc, parser.ParseComments); err != nil {
		t.Fatalf("test parse failed: %v\n%s", err, testSrc)
	}

	// Verify stub details.
	for _, want := range []string{
		`alias "example.com/third/pkg"`,
		`"example.com/mod/internal/edge/dep"`,
		`"net/http"`,
		`// ZeroAll returns every zero-value class.`,
		`// Second paragraph.`,
		`//   - len(xs) > 0`,
		`// Errors: bad_input.`,
		`return nil, nil, nil, nil, *new([4]byte), nil, nil, nil, nil, "", false, 0, 0, 0, *new(alias.Val), nil`,
		"func VoidNoArgs() {\n\tunimplementedKit()\n}",
		"func SingleNamed() error {\n\tunimplementedKit()\n\treturn nil\n}",
		"func GenericFn[T any](_ T) T {\n\tunimplementedKit()\n\treturn *new(T)\n}",
		"func (*Box[T]) Get() T {\n\tunimplementedKit()\n\treturn *new(T)\n}",
		"func (Thing) ValMethod(_ int) {\n\tunimplementedKit()\n}",
		`// trailing comment`,
	} {
		if !strings.Contains(stubSrc, want) {
			t.Errorf("stub missing %q\nfull stub:\n%s", want, stubSrc)
		}
	}

	// Verify test skeleton details.
	for _, want := range []string{
		`a2 []dep.Item`,
		`ZeroAll(a0, a1, a2...)`,
		`VoidNoArgs()`,
		`func TestBox_Get(t *testing.T)`,
		`t.Fatal("unimplemented: edge.kit Box.Get")`,
		`t.Fatal("unimplemented: edge.kit GenericFn")`,
		`recv Thing`,
		`recv.ValMethod(a0)`,
		`func TestFooBar(t *testing.T)`,
		`func TestFooBar_2(t *testing.T)`,
		`func TestFooBar_3(t *testing.T)`,
		`{name: "example 1", vector: "v1.json"}`,
	} {
		if !strings.Contains(testSrc, want) {
			t.Errorf("test skeleton missing %q\nfull test:\n%s", want, testSrc)
		}
	}
}

func TestContractLevelVectorsFallbackAndNoFunctions(t *testing.T) {
	p := writeTempContract(t, `contract: demo.VecOnly
kind: function
version: 1
status: draft
package: internal/demo
owner: P9-01
summary: Function with contract-level vectors only.
vectors: [testdata/a.json, testdata/b.json]
interface:
  go: |
    func VecOnly() int
functions:
  - name: VecOnly
`)
	files, err := Generate(p, Options{ModulePath: "example.com/app"})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	testSrc := string(files[0].Data)
	for _, want := range []string{
		`import "testing"`,
		`{name: "vector testdata/a.json", vector: "testdata/a.json"}`,
		`{name: "vector testdata/b.json", vector: "testdata/b.json"}`,
		`_ = VecOnly()`,
	} {
		if !strings.Contains(testSrc, want) {
			t.Errorf("test skeleton missing %q\n%s", want, testSrc)
		}
	}

	// Module with no functions and no imports should have neither import block nor unused testing import.
	p2 := writeTempContract(t, `contract: demo.empty
kind: module
version: 1
status: draft
package: internal/demo
layer: adapter
allowed_imports: []
owner: P9-01
summary: Empty module.
interface:
  go: |
    type Empty struct{} // eof comment without trailing newline`)
	files2, err := Generate(p2, Options{})
	if err != nil {
		t.Fatalf("Generate empty: %v", err)
	}
	if strings.Contains(string(files2[1].Data), `"testing"`) {
		t.Errorf("empty test skeleton should not import testing:\n%s", files2[1].Data)
	}
	if !strings.Contains(string(files2[2].Data), `// eof comment without trailing newline`) {
		t.Errorf("stub lost EOF trailing comment:\n%s", files2[2].Data)
	}
}

func TestExtraErrorPaths(t *testing.T) {
	// Missing file -> invalid_contract with path as Contract.
	missing := filepath.Join(t.TempDir(), "does-not-exist.yaml")
	if _, err := Generate(missing, Options{}); err == nil {
		t.Fatal("expected error for missing file")
	} else if ge, ok := errors.AsType[*Error](err); !ok || ge.Code != "invalid_contract" || ge.Contract != missing {
		t.Fatalf("got %#v, want invalid_contract for %q", err, missing)
	}

	cases := []struct {
		name     string
		yamlBody string
		opts     Options
		wantCode string
	}{
		{
			name: "init_func",
			yamlBody: `contract: e.init
kind: module
version: 1
status: draft
package: internal/e
layer: adapter
allowed_imports: []
owner: P9-01
summary: init not allowed.
interface:
  go: |
    func init()
`,
			wantCode: "unsupported_declaration",
		},
		{
			name: "blank_package",
			yamlBody: `contract: e.blank
kind: module
version: 1
status: draft
package: internal/_
layer: adapter
allowed_imports: []
owner: P9-01
summary: blank package not allowed.
interface:
  go: |
    type X struct{}
`,
			wantCode: "invalid_package",
		},
		{
			name: "empty_module_path_used_import",
			yamlBody: `contract: e.nomod
kind: module
version: 1
status: draft
package: internal/e
layer: adapter
allowed_imports: [internal/dep]
owner: P9-01
summary: needs ModulePath.
interface:
  go: |
    func F() dep.X
`,
			wantCode: "unresolved_import",
		},
		{
			name: "empty_module_path_unused_allowed_import",
			yamlBody: `contract: e.nomod2
kind: module
version: 1
status: draft
package: internal/e
layer: adapter
allowed_imports: [internal/dep]
owner: P9-01
summary: depguard needs ModulePath.
interface:
  go: |
    type X struct{}
`,
			wantCode: "unresolved_import",
		},
		{
			name: "ts_interface_rejected_in_p3_06",
			yamlBody: `contract: e.ts
kind: function
version: 1
status: draft
package: web/src/e
owner: P9-01
summary: TS interface.
vectors: [v.json]
interface:
  ts: |
    export function f(): void;
`,
			wantCode: "unsupported_declaration",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := writeTempContract(t, tc.yamlBody)
			files, err := Generate(p, tc.opts)
			ge, ok := errors.AsType[*Error](err)
			if !ok || ge.Code != tc.wantCode {
				t.Fatalf("got (%v, %#v), want code %q", files, err, tc.wantCode)
			}
		})
	}
}

func TestCodexReviewFindingsCompileAndBehave(t *testing.T) {
	// Finding 1a: empty and multi-receiver declarations fail cleanly without panicking.
	for _, tc := range []struct {
		name, decl string
	}{
		{"empty_receiver", "func () F()"},
		{"grouped_receiver", "func (a, b T) M()"},
		{"multi_receiver", "func (a T, b U) M()"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := writeTempContract(t, "contract: rev.recv\nkind: module\nversion: 1\nstatus: draft\npackage: internal/rev\nlayer: adapter\nallowed_imports: []\nowner: P9-01\nsummary: Invalid receiver.\ninterface:\n  go: |\n    type T struct{}\n    type U struct{}\n    "+tc.decl+"\n")
			files, err := Generate(p, Options{ModulePath: "example.com/rev"})
			ge, ok := errors.AsType[*Error](err)
			if !ok || ge.Code != "parse_error" || len(files) != 0 {
				t.Fatalf("got (%v, %#v), want parse_error and no files", files, err)
			}
		})
	}

	// Findings 1b, 2, 3, 4: parenthesized receiver, multiline trailing block comments,
	// shadowed predeclared types (type param, receiver type param, forward package type),
	// and testing import alias collisions — all must generate, go vet, and compile with go test -run '^$'.
	yamlBody := `contract: rev.all
kind: module
version: 1
status: draft
package: internal/rev
layer: adapter
allowed_imports: []
owner: P9-01
summary: Covers all four review findings and their sibling cases.
interface:
  go: |
    import testing "io"

    type T struct{} /* first line
    second line */
    // U doc must stay attached to U.
    type U struct{} /* a */ // b

    func (p (T)) M()
    func (p (*T)) PtrM()
    func F[error any]() error
    func Forward() int
    type int struct{}
    type Box[string any] struct{ V string }
    func (b *Box[string]) Get() string
    func ReadAll(r testing.Reader)
functions:
  - name: T.M
    examples:
      - {given: {}, then: {}}
  - name: T.PtrM
    examples:
      - {given: {}, then: {}}
  - name: F
    examples:
      - {given: {}, then: {}}
  - name: ReadAll
    examples:
      - {given: {}, then: {}}
`
	p := writeTempContract(t, yamlBody)
	files, err := Generate(p, Options{ModulePath: "example.com/rev"})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	testSrc := string(files[1].Data)
	stubSrc := string(files[2].Data)

	for _, want := range []string{
		"/* first line\nsecond line */",
		"// U doc must stay attached to U.",
		"/* a */ // b",
		"func F[error any]() error {\n\tunimplementedAll()\n\treturn *new(error)\n}",
		"func Forward() int {\n\tunimplementedAll()\n\treturn *new(int)\n}",
		"func (*Box[string]) Get() string {\n\tunimplementedAll()\n\treturn *new(string)\n}",
	} {
		if !strings.Contains(stubSrc, want) {
			t.Errorf("stub missing %q\n%s", want, stubSrc)
		}
	}
	for _, want := range []string{
		`testing "io"`,
		`testing1 "testing"`,
		`func TestT_M(t *testing1.T)`,
		`t.Run(ex.name, func(t *testing1.T)`,
		`recv.M()`,
		`func TestT_PtrM(t *testing1.T)`,
		`recv.PtrM()`,
		`func TestReadAll(t *testing1.T)`,
		`a0 testing.Reader`,
		`ReadAll(a0)`,
	} {
		if !strings.Contains(testSrc, want) {
			t.Errorf("test skeleton missing %q\n%s", want, testSrc)
		}
	}
	if strings.Contains(testSrc, "TestTM(") {
		t.Errorf("parenthesized receiver misnamed as TestTM:\n%s", testSrc)
	}

	// Also verify declared-type shadowing of `testing` and allowed_imports `testing`.
	p2 := writeTempContract(t, `contract: rev.decltest
kind: module
version: 1
status: draft
package: internal/rev2
layer: adapter
allowed_imports: []
owner: P9-01
summary: Package declares a type named testing.
interface:
  go: |
    type testing struct{}
    func Use(x testing)
functions:
  - name: Use
    examples:
      - {given: {}, then: {}}
`)
	files2, err := Generate(p2, Options{ModulePath: "example.com/rev"})
	if err != nil {
		t.Fatalf("Generate decltest: %v", err)
	}
	p3 := writeTempContract(t, `contract: rev.aliasreuse
kind: module
version: 1
status: draft
package: internal/rev3
layer: adapter
allowed_imports: []
owner: P9-01
summary: Reuses aliased testing import and skips occupied testing1 alias.
interface:
  go: |
    import (
        myt "testing"
        testing1 "fmt"
    )
    func Help(t *myt.T, s testing1.Stringer)
functions:
  - name: Help
    examples:
      - {given: {}, then: {}}
`)
	files3, err := Generate(p3, Options{ModulePath: "example.com/rev"})
	if err != nil {
		t.Fatalf("Generate aliasreuse: %v", err)
	}
	if !strings.Contains(string(files3[1].Data), "func TestHelp(t *myt.T)") {
		t.Errorf("expected reuse of myt alias:\n%s", files3[1].Data)
	}

	// Compile all three generated packages in a temporary module using go vet and go test -run '^$'.
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/rev\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, set := range [][]File{files, files2, files3} {
		for _, f := range set {
			if filepath.Ext(f.Path) != ".go" {
				continue
			}
			dst := filepath.Join(root, filepath.FromSlash(f.Path))
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dst, f.Data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, args := range [][]string{{"vet", "./..."}, {"test", "-run", "^$", "./..."}} {
		cmd := execCommandGo(t, root, args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %v failed: %v\n%s", args, err, out)
		}
	}
}
