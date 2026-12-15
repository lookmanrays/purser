package stubs

import (
	"bytes"
	"embed"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"path"
	"slices"
	"strings"
	"text/template"

	"github.com/lookmanrays/purser/internal/contract"
)

//go:embed templates/*.tmpl
var templateFS embed.FS

var goTemplates = template.Must(template.ParseFS(templateFS, "templates/*.tmpl"))
var goZeroIdents = map[string]string{
	"error": "nil", "any": "nil", "string": `""`, "bool": "false", "int": "0", "int8": "0", "int16": "0", "int32": "0", "int64": "0", "uint": "0", "uint8": "0", "uint16": "0", "uint32": "0", "uint64": "0", "uintptr": "0", "byte": "0", "rune": "0", "float32": "0", "float64": "0", "complex64": "0", "complex128": "0",
}

func generateGo(c *contract.Contract, digest, source string, opts Options) ([]File, error) {
	pkgPath, _ := c.Fields["package"].(string)
	pkgName := path.Base(pkgPath)
	if pkgName == "_" || !token.IsIdentifier(pkgName) || token.IsKeyword(pkgName) {
		return nil, genErr("invalid_package", c.ID, fmt.Sprintf("package name %q is not a valid Go identifier", pkgName))
	}
	wrapped, fset := "package "+pkgName+"\n"+source, token.NewFileSet()
	file, err := parser.ParseFile(fset, "", wrapped, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, genErr("parse_error", c.ID, err.Error())
	}

	rawFuncs, _ := c.Fields["functions"].([]any)
	specByName := map[string]map[string]any{}
	for _, item := range rawFuncs {
		if m := item.(map[string]any); specByName[m["name"].(string)] == nil {
			specByName[m["name"].(string)] = m
		}
	}

	pascal, snake := toPascal(contractBase(c.ID)), toSnake(contractBase(c.ID))
	declared, funcsByName := map[string]bool{}, map[string]*ast.FuncDecl{}
	var rendered []string
	for _, decl := range file.Decls {
		if g, ok := decl.(*ast.GenDecl); ok && g.Tok != token.IMPORT {
			rendered = append(rendered, sliceGenDecl(fset, wrapped, g))
			for _, s := range g.Specs {
				if ts, ok := s.(*ast.TypeSpec); ok {
					declared[ts.Name.Name] = true
				} else if vs, ok := s.(*ast.ValueSpec); ok {
					for _, id := range vs.Names {
						declared[id.Name] = true
					}
				}
			}
		} else if d, ok := decl.(*ast.FuncDecl); ok {
			if d.Body != nil || (d.Recv == nil && d.Name.Name == "init") {
				return nil, genErr("unsupported_declaration", c.ID, fmt.Sprintf("unsupported func declaration %s", d.Name.Name))
			}
			key, _, _ := funcInfo(d)
			funcsByName[key] = d
			if d.Recv == nil {
				declared[d.Name.Name] = true
			}
			rendered = append(rendered, renderFuncStub(fset, wrapped, c.ID, "unimplemented"+pascal, d, specByName[key]))
		}
	}

	allowed := stringSlice(c.Fields["allowed_imports"])
	stubImpBlock, err := resolveGoImports(c.ID, opts.ModulePath, allowed, file.Imports, declared, false, file)
	if err != nil {
		return nil, err
	}

	var files []File
	addFile := func(filePath string, owner Owner, tmpl string, data map[string]any) error {
		data["ContractID"], data["Version"], data["Digest"], data["PackageName"], data["PackagePath"] = c.ID, c.Version, digest, pkgName, pkgPath
		var buf bytes.Buffer
		err := goTemplates.ExecuteTemplate(&buf, tmpl, data)
		out := buf.Bytes()
		if err == nil && strings.HasSuffix(filePath, ".go") {
			out, err = format.Source(out)
		}
		if err != nil {
			return genErr("parse_error", c.ID, err.Error())
		}
		files = append(files, File{filePath, out, owner})
		return nil
	}

	stubName := "zz_stub.go"
	if c.Kind == "function" {
		stubName = "zz_stub_" + snake + ".go"
	}
	stubData := map[string]any{"ImportBlock": stubImpBlock, "Pascal": pascal, "PanicLit": fmt.Sprintf("%q", "unimplemented: "+c.ID), "Decls": rendered}
	if err := addFile(pkgPath+"/"+stubName, Generated, "go_stub.tmpl", stubData); err != nil {
		return nil, err
	}
	tests, skelNodes := buildGoTests(fset, c, rawFuncs, funcsByName)
	skelImpBlock, err := resolveGoImports(c.ID, opts.ModulePath, allowed, file.Imports, declared, len(tests) > 0, skelNodes...)
	if err != nil {
		return nil, err
	}
	if err := addFile(pkgPath+"/"+snake+"_test.go", Author, "go_test.tmpl", map[string]any{"ImportBlock": skelImpBlock, "Tests": tests}); err != nil {
		return nil, err
	}
	if c.Kind == "module" {
		if len(allowed) > 0 && opts.ModulePath == "" {
			return nil, genErr("unresolved_import", c.ID, "allowed_imports requires Options.ModulePath")
		}
		allow := make([]string, len(allowed))
		for i, imp := range allowed {
			allow[i] = opts.ModulePath + "/" + imp + "$"
		}
		slices.Sort(allow)
		if err := addFile(".purser/rules/"+c.ID+".depguard.yml", Generated, "go_depguard.tmpl", map[string]any{"Allow": allow}); err != nil {
			return nil, err
		}
	}
	return files, nil
}

func funcInfo(d *ast.FuncDecl) (key, recvBase string, recvGen bool) {
	if d.Recv == nil {
		return d.Name.Name, "", false
	}
	expr := d.Recv.List[0].Type
	if s, ok := expr.(*ast.StarExpr); ok {
		expr = s.X
	}
	if ix, ok := expr.(*ast.IndexExpr); ok {
		expr, recvGen = ix.X, true
	} else if il, ok := expr.(*ast.IndexListExpr); ok {
		expr, recvGen = il.X, true
	}
	if id, ok := expr.(*ast.Ident); ok {
		return id.Name + "." + d.Name.Name, id.Name, recvGen
	}
	return "", "", recvGen
}

func sliceGenDecl(fset *token.FileSet, src string, d *ast.GenDecl) string {
	start, end := fset.Position(d.Pos()).Offset, fset.Position(d.End()).Offset
	if d.Doc != nil {
		start = fset.Position(d.Doc.Pos()).Offset
	}
	if tail, _, _ := strings.Cut(src[end:], "\n"); strings.HasPrefix(strings.TrimSpace(tail), "/") {
		end += len(tail)
	}
	return strings.TrimSpace(src[start:end])
}

func renderFuncStub(fset *token.FileSet, src, contractID, helperName string, d *ast.FuncDecl, spec map[string]any) string {
	var doc, recv, tp, retLine string
	if spec != nil {
		head := fmt.Sprintf("%s is specified by contract %s.", d.Name.Name, contractID)
		if d.Doc != nil {
			head = strings.TrimSuffix(d.Doc.Text(), "\n")
		}
		blocks := []string{head}
		for _, s := range [2][2]string{{"Pre:", "pre"}, {"Post:", "post"}} {
			if items := stringSlice(spec[s[1]]); len(items) > 0 {
				blocks = append(blocks, s[0]+"\n  - "+strings.Join(items, "\n  - "))
			}
		}
		if errs := stringSlice(spec["errors"]); len(errs) > 0 {
			blocks = append(blocks, "Errors: "+strings.Join(errs, ", ")+".")
		}
		for _, l := range strings.Split(strings.Join(blocks, "\n\n"), "\n") {
			doc += strings.TrimRight("// "+l, " ") + "\n"
		}
	} else if d.Doc != nil {
		doc = strings.TrimSpace(src[fset.Position(d.Doc.Pos()).Offset:fset.Position(d.Doc.End()).Offset]) + "\n"
	}
	if d.Recv != nil {
		recv = "(" + formatNode(fset, d.Recv.List[0].Type) + ") "
	}
	if d.Type.TypeParams != nil {
		tp = src[fset.Position(d.Type.TypeParams.Pos()).Offset:fset.Position(d.Type.TypeParams.End()).Offset]
	}
	var params, res, zeros []string
	for _, pt := range flatFields(d.Type.Params) {
		params = append(params, "_ "+formatNode(fset, pt))
	}
	for _, rt := range flatFields(d.Type.Results) {
		res, zeros = append(res, formatNode(fset, rt)), append(zeros, goZeroValue(fset, rt))
	}
	resSig := strings.Join(res, ", ")
	if len(res) > 1 {
		resSig = "(" + resSig + ")"
	}
	if len(zeros) > 0 {
		retLine = "\treturn " + strings.Join(zeros, ", ") + "\n"
	}
	return doc + fmt.Sprintf("func %s%s%s(%s) %s {\n\t%s()\n%s}", recv, d.Name.Name, tp, strings.Join(params, ", "), resSig, helperName, retLine)
}

func flatFields(fl *ast.FieldList) (out []ast.Expr) {
	if fl != nil {
		for _, f := range fl.List {
			for range max(1, len(f.Names)) {
				out = append(out, f.Type)
			}
		}
	}
	return out
}

func goZeroValue(fset *token.FileSet, expr ast.Expr) string {
	switch t := ast.Unparen(expr).(type) {
	case *ast.StarExpr, *ast.MapType, *ast.ChanType, *ast.FuncType, *ast.InterfaceType:
		return "nil"
	case *ast.ArrayType:
		if t.Len == nil {
			return "nil"
		}
	case *ast.Ident:
		if z, ok := goZeroIdents[t.Name]; ok {
			return z
		}
	}
	return "*new(" + formatNode(fset, expr) + ")"
}

func buildGoTests(fset *token.FileSet, c *contract.Contract, rawFuncs []any, funcsByName map[string]*ast.FuncDecl) (tests []map[string]any, skelNodes []ast.Node) {
	vectors, used := stringSlice(c.Fields["vectors"]), map[string]bool{}
	for _, item := range rawFuncs {
		m := item.(map[string]any)
		fnName := m["name"].(string)
		target, baseName, rb, gen := funcsByName[fnName], "Test"+toPascal(fnName), "", false
		if target != nil && target.Recv != nil {
			_, rb, gen = funcInfo(target)
			baseName = "Test" + rb + "_" + target.Name.Name
		}
		testName := baseName
		for n := 2; used[testName]; n++ {
			testName = fmt.Sprintf("%s_%d", baseName, n)
		}
		used[testName] = true

		var rows []string
		exs, _ := m["examples"].([]any)
		for i, ex := range exs {
			em, name := ex.(map[string]any), fmt.Sprintf("example %d", i+1)
			if vec, ok := em["vector"].(string); ok {
				rows = append(rows, fmt.Sprintf("{name: %q, vector: %q}", name, vec))
			} else {
				rows = append(rows, fmt.Sprintf("{name: %q, given: %s, then: %s}", name, renderGoValue(em["given"]), renderGoValue(em["then"])))
			}
		}
		if len(rows) == 0 {
			for _, vec := range vectors {
				rows = append(rows, fmt.Sprintf("{name: %q, vector: %q}", "vector "+vec, vec))
			}
		}

		body := fmt.Sprintf("t.Fatal(%q)", "unimplemented: "+c.ID+" "+fnName)
		if target != nil && (target.Type.TypeParams == nil || len(target.Type.TypeParams.List) == 0) && !gen {
			var vars, args []string
			call := target.Name.Name
			if target.Recv != nil {
				rt := target.Recv.List[0].Type
				skelNodes, vars, call = append(skelNodes, rt), append(vars, "recv "+formatNode(fset, rt)), "recv."+call
			}
			for i, pt := range flatFields(target.Type.Params) {
				arg := fmt.Sprintf("a%d", i)
				if ell, ok := pt.(*ast.Ellipsis); ok {
					pt, arg = &ast.ArrayType{Elt: ell.Elt}, arg+"..."
				}
				skelNodes, vars, args = append(skelNodes, pt), append(vars, fmt.Sprintf("a%d %s", i, formatNode(fset, pt))), append(args, arg)
			}
			body = call + "(" + strings.Join(args, ", ") + ")"
			if n := len(flatFields(target.Type.Results)); n > 0 {
				body = strings.TrimSuffix(strings.Repeat("_, ", n), ", ") + " = " + body
			}
			if len(vars) > 0 {
				body = "var (\n" + strings.Join(vars, "\n") + "\n)\n" + body
			}
		}
		tests = append(tests, map[string]any{"Name": testName, "Body": body, "Rows": rows})
	}
	return tests, skelNodes
}

func formatNode(fset *token.FileSet, node any) string {
	var buf bytes.Buffer
	_ = format.Node(&buf, fset, node)
	return buf.String()
}
