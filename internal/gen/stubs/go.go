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
var goZeroIdents = map[string]string{"error": "nil", "any": "nil", "string": `""`, "bool": "false", "int": "0", "int8": "0", "int16": "0", "int32": "0", "int64": "0", "uint": "0", "uint8": "0", "uint16": "0", "uint32": "0", "uint64": "0", "uintptr": "0", "byte": "0", "rune": "0", "float32": "0", "float64": "0", "complex64": "0", "complex128": "0"}

func generateGo(c *contract.Contract, digest, source string, opts Options) ([]File, error) {
	pkgPath := c.Fields["package"].(string)
	pkgName := path.Base(pkgPath)
	if pkgName == "_" || !token.IsIdentifier(pkgName) || token.IsKeyword(pkgName) {
		return nil, genErr("invalid_package", c.ID, fmt.Sprintf("package name %q is not a valid Go identifier", pkgName))
	}
	wrapped, fset := "package "+pkgName+"\n"+source, token.NewFileSet()
	file, err := parser.ParseFile(fset, "", wrapped, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, genErr("parse_error", c.ID, err.Error())
	}

	declared, funcsByName := map[string]bool{}, map[string]*ast.FuncDecl{}
	for _, decl := range file.Decls {
		if g, ok := decl.(*ast.GenDecl); ok && g.Tok != token.IMPORT {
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
			if d.Recv != nil && (len(d.Recv.List) != 1 || len(d.Recv.List[0].Names) > 1) {
				return nil, genErr("parse_error", c.ID, fmt.Sprintf("invalid receiver on %s", d.Name.Name))
			}
			if d.Recv == nil {
				declared[d.Name.Name], funcsByName[d.Name.Name] = true, d
			} else if rb, _, _ := recvInfo(d.Recv.List[0].Type); rb != "" {
				funcsByName[rb+"."+d.Name.Name] = d
			}
		}
	}

	allowed := stringSlice(c.Fields["allowed_imports"])
	stubImpBlock, _, err := resolveGoImports(c.ID, opts.ModulePath, allowed, file.Imports, declared, false, file)
	if err != nil {
		return nil, err
	}
	rawFuncs, _ := c.Fields["functions"].([]any)
	tests, skelNodes, specByName := buildGoTests(fset, c, rawFuncs, funcsByName)
	skelImpBlock, testPkg, err := resolveGoImports(c.ID, opts.ModulePath, allowed, file.Imports, declared, len(tests) > 0, skelNodes...)
	if err != nil {
		return nil, err
	}

	pascal, snake := toPascal(contractBase(c.ID)), toSnake(contractBase(c.ID))
	var rendered []string
	for i, decl := range file.Decls {
		if g, ok := decl.(*ast.GenDecl); ok && g.Tok != token.IMPORT {
			rendered = append(rendered, sliceGenDecl(fset, file, wrapped, i))
		} else if d, ok := decl.(*ast.FuncDecl); ok {
			rendered = append(rendered, renderFuncStub(fset, wrapped, c.ID, "unimplemented"+pascal, d, specByName, declared))
		}
	}

	type outSpec struct {
		path, tmpl string
		owner      Owner
		data       map[string]any
	}
	outs := []outSpec{
		{pkgPath + "/" + pick(c.Kind == "function", "zz_stub_"+snake+".go", "zz_stub.go"), "go_stub.tmpl", Generated, map[string]any{"ImportBlock": stubImpBlock, "Pascal": pascal, "PanicLit": fmt.Sprintf("%q", "unimplemented: "+c.ID), "Decls": rendered}},
		{pkgPath + "/" + snake + "_test.go", "go_test.tmpl", Author, map[string]any{"ImportBlock": skelImpBlock, "TestPkg": testPkg, "Tests": tests}},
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
		outs = append(outs, outSpec{".purser/rules/" + c.ID + ".depguard.yml", "go_depguard.tmpl", Generated, map[string]any{"Allow": allow}})
	}
	var files []File
	for _, o := range outs {
		o.data["ContractID"], o.data["Version"], o.data["Digest"], o.data["PackageName"], o.data["PackagePath"] = c.ID, c.Version, digest, pkgName, pkgPath
		var buf bytes.Buffer
		err := goTemplates.ExecuteTemplate(&buf, o.tmpl, o.data)
		out := buf.Bytes()
		if err == nil && strings.HasSuffix(o.path, ".go") {
			out, err = format.Source(out)
		}
		if err != nil {
			return nil, genErr("parse_error", c.ID, err.Error())
		}
		files = append(files, File{o.path, out, o.owner})
	}
	return files, nil
}

func recvInfo(expr ast.Expr) (base string, generic bool, params []ast.Expr) {
	expr = ast.Unparen(expr)
	if s, ok := expr.(*ast.StarExpr); ok {
		expr = ast.Unparen(s.X)
	}
	if ix, ok := expr.(*ast.IndexExpr); ok {
		expr, generic, params = ast.Unparen(ix.X), true, []ast.Expr{ix.Index}
	} else if il, ok := expr.(*ast.IndexListExpr); ok {
		expr, generic, params = ast.Unparen(il.X), true, il.Indices
	}
	if id, ok := expr.(*ast.Ident); ok {
		return id.Name, generic, params
	}
	return "", generic, params
}

func sliceGenDecl(fset *token.FileSet, file *ast.File, src string, i int) string {
	d := file.Decls[i].(*ast.GenDecl)
	start, end, endLine, nextPos := fset.Position(d.Pos()).Offset, fset.Position(d.End()).Offset, fset.Position(d.End()).Line, token.NoPos
	if d.Doc != nil {
		start = fset.Position(d.Doc.Pos()).Offset
	}
	if i+1 < len(file.Decls) {
		nextPos = file.Decls[i+1].Pos()
		if g, ok := file.Decls[i+1].(*ast.GenDecl); ok && g.Doc != nil {
			nextPos = g.Doc.Pos()
		} else if f, ok := file.Decls[i+1].(*ast.FuncDecl); ok && f.Doc != nil {
			nextPos = f.Doc.Pos()
		}
	}
	for _, cg := range file.Comments {
		for _, cm := range cg.List {
			if cm.Pos() >= d.End() && (!nextPos.IsValid() || cm.Pos() < nextPos) && fset.Position(cm.Pos()).Line == endLine {
				end, endLine = fset.Position(cm.End()).Offset, fset.Position(cm.End()).Line
			}
		}
	}
	return strings.TrimSpace(src[start:end])
}

func renderFuncStub(fset *token.FileSet, src, contractID, helperName string, d *ast.FuncDecl, specByName map[string]map[string]any, declared map[string]bool) string {
	var doc, recv, tp string
	key, tpNames := d.Name.Name, map[string]bool{}
	if d.Recv != nil {
		rb, _, rp := recvInfo(d.Recv.List[0].Type)
		key, recv = rb+"."+d.Name.Name, "("+formatNode(fset, d.Recv.List[0].Type)+") "
		for _, p := range rp {
			if id, ok := ast.Unparen(p).(*ast.Ident); ok {
				tpNames[id.Name] = true
			}
		}
	}
	if spec := specByName[key]; spec != nil {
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
		doc = strings.ReplaceAll("// "+strings.ReplaceAll(strings.Join(blocks, "\n\n"), "\n", "\n// ")+"\n", "// \n", "//\n")
	} else if d.Doc != nil {
		doc = strings.TrimSpace(src[fset.Position(d.Doc.Pos()).Offset:fset.Position(d.Doc.End()).Offset]) + "\n"
	}
	if d.Type.TypeParams != nil {
		tp = src[fset.Position(d.Type.TypeParams.Pos()).Offset:fset.Position(d.Type.TypeParams.End()).Offset]
		for _, f := range d.Type.TypeParams.List {
			for _, id := range f.Names {
				tpNames[id.Name] = true
			}
		}
	}
	var params, res, zeros []string
	for _, pt := range flatFields(d.Type.Params) {
		params = append(params, "_ "+formatNode(fset, pt))
	}
	for _, rt := range flatFields(d.Type.Results) {
		res = append(res, formatNode(fset, rt))
		z := "*new(" + formatNode(fset, rt) + ")"
		switch t := ast.Unparen(rt).(type) {
		case *ast.StarExpr, *ast.MapType, *ast.ChanType, *ast.FuncType, *ast.InterfaceType:
			z = "nil"
		case *ast.ArrayType:
			z = pick(t.Len == nil, "nil", z)
		case *ast.Ident:
			if v, ok := goZeroIdents[t.Name]; ok && !declared[t.Name] && !tpNames[t.Name] {
				z = v
			}
		}
		zeros = append(zeros, z)
	}
	resSig := pick(len(res) > 1, "("+strings.Join(res, ", ")+")", strings.Join(res, ", "))
	retLine := pick(len(zeros) > 0, "\treturn "+strings.Join(zeros, ", ")+"\n", "")
	return doc + fmt.Sprintf("func %s%s%s(%s) %s {\n\t%s()\n%s}", recv, d.Name.Name, tp, strings.Join(params, ", "), resSig, helperName, retLine)
}

func flatFields(fl *ast.FieldList) (out []ast.Expr) {
	if fl != nil {
		for _, f := range fl.List {
			out = append(out, slices.Repeat([]ast.Expr{f.Type}, max(1, len(f.Names)))...)
		}
	}
	return out
}

func buildGoTests(fset *token.FileSet, c *contract.Contract, rawFuncs []any, funcsByName map[string]*ast.FuncDecl) (tests []map[string]any, skelNodes []ast.Node, specByName map[string]map[string]any) {
	vectors, used, specByName := stringSlice(c.Fields["vectors"]), map[string]bool{}, map[string]map[string]any{}
	for _, item := range rawFuncs {
		m := item.(map[string]any)
		fnName := m["name"].(string)
		if specByName[fnName] == nil {
			specByName[fnName] = m
		}
		target, baseName, gen := funcsByName[fnName], "Test"+toPascal(fnName), false
		if target != nil && target.Recv != nil {
			rb, g, _ := recvInfo(target.Recv.List[0].Type)
			baseName, gen = "Test"+rb+"_"+target.Name.Name, g
		}
		testName := baseName
		for n := 2; used[testName]; n++ {
			testName = fmt.Sprintf("%s_%d", baseName, n)
		}
		used[testName] = true

		var rows []string
		if exs, _ := m["examples"].([]any); len(exs) > 0 {
			for i, ex := range exs {
				em, name := ex.(map[string]any), fmt.Sprintf("example %d", i+1)
				if vec, ok := em["vector"].(string); ok {
					rows = append(rows, fmt.Sprintf("{name: %q, vector: %q}", name, vec))
				} else {
					rows = append(rows, fmt.Sprintf("{name: %q, given: %s, then: %s}", name, renderGoValue(em["given"]), renderGoValue(em["then"])))
				}
			}
		} else {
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
			n := len(flatFields(target.Type.Results))
			body = pick(n > 0, strings.TrimSuffix(strings.Repeat("_, ", n), ", ")+" = ", "") + call + "(" + strings.Join(args, ", ") + ")"
			body = pick(len(vars) > 0, "var (\n"+strings.Join(vars, "\n")+"\n)\n"+body, body)
		}
		tests = append(tests, map[string]any{"Name": testName, "Body": body, "Rows": rows})
	}
	return tests, skelNodes, specByName
}

func formatNode(fset *token.FileSet, node any) string {
	var buf bytes.Buffer
	_ = format.Node(&buf, fset, node)
	return buf.String()
}
