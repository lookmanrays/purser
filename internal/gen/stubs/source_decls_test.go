package stubs

import (
	"errors"
	"go/ast"
	"maps"
	"slices"
	"strings"
	"testing"
)

const cartHelper = "unimplementedCart"

func guardGoSourcePanic(t *testing.T) {
	if r := recover(); r != nil {
		t.Fatalf("panic: %v", r)
	}
}

func mustParseGoSource(t *testing.T, name, declarations string) goSource {
	t.Helper()
	src, err := parseGoSource(name, declarations)
	if err != nil {
		t.Fatalf("parseGoSource: %v", err)
	}
	if src.Set == nil || src.File == nil || src.File.Name == nil {
		t.Fatal("parseGoSource returned an incomplete source index")
	}
	if got := src.File.Name.Name; got != name {
		t.Errorf("package = %q, want %q", got, name)
	}
	return src
}

func checkGoSourceIndex(t *testing.T, src goSource, declared, functions []string) {
	t.Helper()
	wantDeclared := make(map[string]bool, len(declared))
	for _, name := range declared {
		wantDeclared[name] = true
	}
	if !maps.Equal(src.Declared, wantDeclared) {
		t.Errorf("Declared = %v, want %v", src.Declared, wantDeclared)
	}
	gotFunctions := slices.Sorted(maps.Keys(src.Functions))
	if wantFunctions := slices.Sorted(slices.Values(functions)); !slices.Equal(gotFunctions, wantFunctions) {
		t.Errorf("Functions keys = %v, want %v", gotFunctions, wantFunctions)
	}

	var decls []*ast.FuncDecl
	for _, d := range src.File.Decls {
		if f, ok := d.(*ast.FuncDecl); ok {
			decls = append(decls, f)
		}
	}
	if len(decls) != len(functions) {
		t.Fatalf("AST has %d function and method declarations, want %d", len(decls), len(functions))
	}
	for i, key := range functions {
		if src.Functions[key] != decls[i] {
			t.Errorf("Functions[%q] does not point to its AST declaration", key)
		}
	}
}

func TestAC1_GoSourceSpanExample(t *testing.T) {
	defer guardGoSourcePanic(t)
	// The CRLF example from gen.go-source.
	const raw = "var X = 1 /* first\r\nsecond */\r\nfunc F() int\r\n"
	src := mustParseGoSource(t, "cart", raw)
	checkGoSourceIndex(t, src, []string{"F", "X"}, []string{"F"})
	if len(src.File.Decls) != 2 {
		t.Fatalf("AST has %d declarations, want 2", len(src.File.Decls))
	}
	d, ok := src.File.Decls[0].(*ast.GenDecl)
	if !ok {
		t.Fatalf("first declaration has AST type %T, want *ast.GenDecl", src.File.Decls[0])
	}
	if got, want := src.declarationText(d), "var X = 1 /* first\nsecond */"; got != want {
		t.Errorf("declarationText(X) = %q, want %q", got, want)
	}
}

func TestAC1_GoSourceSpans(t *testing.T) {
	defer guardGoSourcePanic(t)
	// Extend the X and F examples in gen.go-source with consecutive trailing
	// comments and a following declaration with its own doc comment.
	const xLeading = "// X documents the variable."
	const xStart = "var X = 1"
	const xTrailing = "/* first\nsecond — */  /* third */ \t// last"
	const fLeading = "// F documents the function."
	const fStart = "func F() int"
	const fTrailing = "// authored note"
	const nextLeading = "/* Next documents the constant. */"
	const nextStart = "const Next = 2"
	const gStart = "func G() int"
	const declarations = xLeading + "\n" + xStart + " " + xTrailing + "\n" +
		fLeading + "\n" + fStart + " " + fTrailing + "\n" +
		nextLeading + "\n" + nextStart + "\n" + gStart + "\n"

	want := []struct {
		start, trailing, declaration string
	}{
		{xStart, xTrailing, xLeading + "\n" + xStart + " " + xTrailing},
		{fStart, fTrailing, ""},
		{nextStart, "", nextLeading + "\n" + nextStart},
		{gStart, "", ""},
	}
	for _, ending := range []struct{ name, newline string }{{"LF", "\n"}, {"CRLF", "\r\n"}} {
		t.Run(ending.name, func(t *testing.T) {
			defer guardGoSourcePanic(t)
			src := mustParseGoSource(t, "cart", strings.ReplaceAll(declarations, "\n", ending.newline))
			prefix, found := strings.CutSuffix(src.Text, declarations)
			if !found || strings.TrimSpace(prefix) != "package cart" || strings.Contains(src.Text, "\r\n") {
				t.Fatalf("Text = %q, want the package clause followed by %q", src.Text, declarations)
			}
			if len(src.File.Comments) == 0 {
				t.Error("AST has no comments")
			}
			if len(src.File.Decls) != len(want) {
				t.Fatalf("AST has %d declarations, want %d", len(src.File.Decls), len(want))
			}
			checkGoSourceIndex(t, src, []string{"X", "F", "Next", "G"}, []string{"F", "G"})
			for i, w := range want {
				d := src.File.Decls[i]
				wantOffset := strings.Index(src.Text, w.start)
				if got := src.Set.Position(d.Pos()).Offset; got != wantOffset {
					t.Errorf("%s starts at byte %d, want %d", w.start, got, wantOffset)
				}
				if got := src.trailingText(d); got != w.trailing {
					t.Errorf("trailingText(%s) = %q, want %q", w.start, got, w.trailing)
				}
				if w.declaration != "" {
					gen, ok := d.(*ast.GenDecl)
					if !ok {
						t.Fatalf("%s has AST type %T, want *ast.GenDecl", w.start, d)
					}
					if got := src.declarationText(gen); got != w.declaration {
						t.Errorf("declarationText(%s) = %q, want %q", w.start, got, w.declaration)
					}
				}
			}
		})
	}
}

func TestAC1_GoSourceErrorCodes(t *testing.T) {
	defer guardGoSourcePanic(t)
	for _, tc := range []struct{ name, declarations, code string }{
		{"syntax", "var X = ", "parse_error"},
		{"function body", "func F() int { return 1 }", "unsupported_declaration"},
		{"method body", "type Cart struct{}\nfunc (Cart) F() {}", "unsupported_declaration"},
		{"top-level init", "func init()", "unsupported_declaration"},
		{"slice receiver", "type Cart struct{}\nfunc (c []Cart) F()", "parse_error"},
		{"qualified receiver", "func (pkg.Cart) F()", "parse_error"},
		{"empty receiver", "func () F()", "parse_error"},
		{"multiple receivers", "type Cart struct{}\nfunc (a, b Cart) F()", "parse_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guardGoSourcePanic(t)
			_, err := parseGoSource("cart", tc.declarations)
			var sourceErr *goSourceError
			if !errors.As(err, &sourceErr) || sourceErr == nil {
				t.Fatalf("error = (%T) %v, want *goSourceError with code %q", err, err, tc.code)
			}
			if got := sourceErr.Code; got != tc.code {
				t.Errorf("error code = %q, want %q", got, tc.code)
			}
		})
	}
}

func TestAC2_GoSourceReservedBindings(t *testing.T) {
	defer guardGoSourcePanic(t)
	emitted := []string{"TestF"}
	for _, tc := range []struct {
		name, declarations string
		tests              []string
		imports            []goSourceImport
		want               string
	}{
		{name: "package helper", declarations: "var unimplementedCart = 1", want: cartHelper},
		{name: "package panic", declarations: "func panic()", want: "panic"},
		{name: "package nil", declarations: "const nil = 1", want: "nil"},
		{name: "package false", declarations: "type false int", want: "false"},
		{name: "package new", declarations: "var new int", want: "new"},
		{name: "retained base binding", imports: []goSourceImport{{Name: "panic", Path: "io"}}, want: "panic"},
		{name: "retained scaffold argument", tests: emitted, imports: []goSourceImport{{Name: "a0", Path: "io"}}, want: "a0"},
		{name: "canonical testing", tests: emitted, imports: []goSourceImport{{Name: "testing", Path: "testing"}}},
		{name: "other testing import", tests: emitted, imports: []goSourceImport{{Name: "testing", Path: "io"}}, want: "testing"},
		{name: "ignored blank import", tests: emitted, imports: []goSourceImport{{Name: "_", Path: "example.invalid/new"}}},
		{name: "unretained import", declarations: "import new \"io\""},
		{name: "function type parameter", declarations: "func F[new any]() new", want: "new"},
		{name: "function type-parameter list", declarations: "func F[T, false any]() T", want: "false"},
		{name: "receiver type parameter", declarations: "type Cart[T any] struct{}\nfunc (c *Cart[nil]) F() nil", want: "nil"},
		{name: "receiver type-parameter list", declarations: "type Cart[T, U any] struct{}\nfunc (c Cart[T, unimplementedCart]) F() T", want: cartHelper},
		{name: "ordinary parameter", declarations: "func F(t int) int", tests: emitted},
		{name: "ordinary parameters with stub names", declarations: "func F(unimplementedCart, panic, nil, false, new int) int"},
		{name: "scaffold disabled", declarations: "var true, string, any, testing, t, examples, ex, recv, a0, TestF int"},
		{name: "non-argument spellings", declarations: "var a, a0x, a١ int", tests: emitted},
		{name: "other scopes", declarations: "type Cart struct{ a0 int }\nfunc (Cart) new() other.nil\nfunc F[panic, recv any]() panic", tests: emitted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guardGoSourcePanic(t)
			src := mustParseGoSource(t, "cart", tc.declarations)
			if got := src.collision(cartHelper, tc.tests, tc.imports); got != tc.want {
				t.Errorf("collision = %q, want %q", got, tc.want)
			}
		})
	}

	// Each of these names is reserved only when a skeleton has emitted tests.
	for _, name := range []string{"true", "string", "any", "testing", "t", "examples", "ex", "recv", "a0", "a123", "TestF"} {
		t.Run("scaffold/"+name, func(t *testing.T) {
			defer guardGoSourcePanic(t)
			src := mustParseGoSource(t, "cart", "var "+name+" int")
			if got := src.collision(cartHelper, emitted, nil); got != name {
				t.Errorf("collision = %q, want %q", got, name)
			}
		})
	}
}

func TestAC2_GoSourceFirstCollision(t *testing.T) {
	defer guardGoSourcePanic(t)
	for _, tc := range []struct {
		name, declarations string
		tests              []string
		imports            []goSourceImport
		want               string
	}{
		{
			name: "emitted names including suffix", declarations: "var TestG, TestF_2, new int",
			tests: []string{"TestG", "TestF_2"}, imports: []goSourceImport{{Name: "a10", Path: "io"}, {Name: "a2", Path: "fmt"}},
			want: "TestF_2",
		},
		{
			name: "lexical import order", declarations: "var new int",
			tests: []string{"TestF", "TestG"}, imports: []goSourceImport{{Name: "a2", Path: "fmt"}, {Name: "a10", Path: "io"}},
			want: "a10",
		},
		{
			name: "type parameter before package and file bindings", declarations: "var panic int\nfunc F[false any]() false",
			tests: []string{"TestF", "TestG"}, imports: []goSourceImport{{Name: "nil", Path: "io"}, {Name: "new", Path: "fmt"}},
			want: "false",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guardGoSourcePanic(t)
			src := mustParseGoSource(t, "cart", tc.declarations)
			reverseTests := slices.Clone(tc.tests)
			slices.Reverse(reverseTests)
			reverseImports := slices.Clone(tc.imports)
			slices.Reverse(reverseImports)
			for _, order := range []struct {
				name    string
				tests   []string
				imports []goSourceImport
			}{
				{"original", tc.tests, tc.imports},
				{"tests reversed", reverseTests, tc.imports},
				{"imports reversed", tc.tests, reverseImports},
				{"both reversed and duplicated", append(slices.Clone(reverseTests), reverseTests...), append(slices.Clone(reverseImports), reverseImports...)},
			} {
				if got := src.collision(cartHelper, order.tests, order.imports); got != tc.want {
					t.Errorf("%s collision = %q, want %q", order.name, got, tc.want)
				}
			}
		})
	}
}

func TestAC3_GoSourceExamplesAndReceiverKeys(t *testing.T) {
	defer guardGoSourcePanic(t)
	// The billing.ApplyCredit and shop.cart declarations are from gen.stubs.
	for _, tc := range []struct {
		name, pkg, declarations string
		declared, functions     []string
	}{
		{
			name: "billing.ApplyCredit", pkg: "billing",
			declarations: "func ApplyCredit(ctx context.Context, inv Invoice, c Credit) (Invoice, error)\n",
			declared:     []string{"ApplyCredit"}, functions: []string{"ApplyCredit"},
		},
		{
			name: "shop.cart", pkg: "cart",
			declarations: `// Cart holds line items.
type Cart struct {
    Lines []Line
}

type Line struct {
    SKU   string
    Price money.Amount
}

// ErrEmpty is returned for a cart with no lines.
var ErrEmpty = errors.New("cart is empty")

func (c *Cart) Total(ctx context.Context) (money.Amount, error)
`,
			declared: []string{"Cart", "Line", "ErrEmpty"}, functions: []string{"Cart.Total"},
		},
		{
			name: "generic receivers", pkg: "cart",
			declarations: `type Box[T any] struct{}
type Pair[T, U any] struct{}
func (b Box[T]) Value() T
func (p *(Pair[T, U])) Values() (T, U)
func (Box[T]) init()
func Value()
`,
			declared: []string{"Box", "Pair", "Value"}, functions: []string{"Box.Value", "Pair.Values", "Box.init", "Value"},
		},
		{
			name: "unavailable package and unresolved qualifier", pkg: "cart",
			declarations: `import missing "example.invalid/p3-06a/no-package"
const A, B = 1, 2
var X, Y missing.Value
func F(unknown.Type) missing.Value
`,
			declared: []string{"A", "B", "X", "Y", "F"}, functions: []string{"F"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guardGoSourcePanic(t)
			src := mustParseGoSource(t, tc.pkg, tc.declarations)
			checkGoSourceIndex(t, src, tc.declared, tc.functions)
		})
	}
}
