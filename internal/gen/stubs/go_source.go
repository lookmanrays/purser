// Package stubs contains the declarations for contract stub generation.
package stubs

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strings"
)

type goSource struct {
	Text      string
	Set       *token.FileSet
	File      *ast.File
	Declared  map[string]bool
	Functions map[string]*ast.FuncDecl
}

type goSourceImport struct {
	Name string
	Path string
}

type goSourceError struct {
	Code   string
	Detail string
}

func (e *goSourceError) Error() string { return e.Code + ": " + e.Detail }

func parseGoSource(packageName, declarations string) (goSource, error) {
	s := goSource{
		Text:      "package " + packageName + "\n" + strings.ReplaceAll(declarations, "\r\n", "\n"),
		Set:       token.NewFileSet(),
		Declared:  make(map[string]bool),
		Functions: make(map[string]*ast.FuncDecl),
	}
	file, err := parser.ParseFile(s.Set, "", s.Text, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return goSource{}, &goSourceError{Code: "parse_error", Detail: err.Error()}
	}
	s.File = file

	for i, decl := range s.File.Decls {
		var doc **ast.CommentGroup
		switch d := decl.(type) {
		case *ast.GenDecl:
			s.indexPackageNames(d)
			doc = &d.Doc
		case *ast.FuncDecl:
			doc = &d.Doc
			name := d.Name.Name
			if d.Body != nil || (d.Recv == nil && name == "init") {
				pos := s.Set.PositionFor(d.Pos(), false)
				return goSource{}, &goSourceError{
					Code:   "unsupported_declaration",
					Detail: fmt.Sprintf("%s: unsupported func declaration %s", pos, name),
				}
			}
			if d.Recv == nil {
				s.Declared[name] = true
			} else {
				base, _ := goReceiverBindings(d)
				if base == "" {
					pos := s.Set.PositionFor(d.Recv.Pos(), false)
					return goSource{}, &goSourceError{
						Code:   "parse_error",
						Detail: fmt.Sprintf("%s: invalid receiver on %s", pos, name),
					}
				}
				name = base + "." + name
			}
			s.Functions[name] = d
		}
		if i > 0 && doc != nil && *doc != nil {
			*doc = s.ownedGoDoc(s.File.Decls[i-1], *doc)
		}
	}
	return s, nil
}

func (s goSource) indexPackageNames(d *ast.GenDecl) {
	for _, spec := range d.Specs {
		switch spec := spec.(type) {
		case *ast.TypeSpec:
			s.Declared[spec.Name.Name] = true
		case *ast.ValueSpec:
			for _, name := range spec.Names {
				s.Declared[name.Name] = true
			}
		}
	}
}

func goReceiverBindings(fn *ast.FuncDecl) (string, []string) {
	recv := fn.Recv.List
	if len(recv) != 1 || len(recv[0].Names) > 1 {
		return "", nil
	}
	base := ast.Unparen(recv[0].Type)
	if ptr, ok := base.(*ast.StarExpr); ok {
		base = ast.Unparen(ptr.X)
	}
	var args []ast.Expr
	switch e := base.(type) {
	case *ast.IndexExpr:
		base, args = ast.Unparen(e.X), []ast.Expr{e.Index}
	case *ast.IndexListExpr:
		base, args = ast.Unparen(e.X), e.Indices
	}
	id, ok := base.(*ast.Ident)
	if !ok || id.Name == "_" {
		return "", nil
	}
	receiverNames := make(map[string]bool)
	for _, name := range recv[0].Names {
		receiverNames[name.Name] = name.Name != "_"
	}
	var names []string
	for _, arg := range args {
		param, ok := arg.(*ast.Ident)
		if !ok || receiverNames[param.Name] {
			return "", nil
		}
		receiverNames[param.Name] = param.Name != "_"
		names = append(names, param.Name)
	}
	for _, fields := range []*ast.FieldList{fn.Type.TypeParams, fn.Type.Params, fn.Type.Results} {
		if fields != nil {
			for _, field := range fields.List {
				for _, name := range field.Names {
					if receiverNames[name.Name] {
						return "", nil
					}
				}
			}
		}
	}
	return id.Name, names
}

// A multiline trailing block can insert a Go semicolon before the next
// comment on the block's ending line. The parser can group that comment with
// the next declaration's docs even though it continues the trailing span.
func (s goSource) ownedGoDoc(previous ast.Decl, doc *ast.CommentGroup) *ast.CommentGroup {
	_, previousEnd := s.trailingCommentSpan(previous)
	file := s.Set.File(doc.Pos())
	for i, comment := range doc.List {
		if file.Offset(comment.Pos()) >= previousEnd {
			if i == 0 {
				return doc
			}
			return &ast.CommentGroup{List: doc.List[i:]}
		}
	}
	return nil
}

func (s goSource) declarationText(d *ast.GenDecl) string {
	file := s.Set.File(d.Pos())
	start := file.Offset(d.Pos())
	if d.Doc != nil {
		start = file.Offset(d.Doc.Pos())
	}
	_, end := s.trailingCommentSpan(d)
	return strings.TrimSpace(s.Text[start:end])
}

func (s goSource) trailingText(d ast.Decl) string {
	start, end := s.trailingCommentSpan(d)
	return s.Text[start:end]
}

func (s goSource) trailingCommentSpan(d ast.Decl) (start, end int) {
	file := s.Set.File(d.Pos())
	declEnd := file.Offset(d.End())
	start, end = declEnd, declEnd

	groups := s.File.Comments
	first := sort.Search(len(groups), func(i int) bool {
		comments := groups[i].List
		return comments[len(comments)-1].Pos() >= d.End()
	})
	for _, group := range groups[first:] {
		for _, comment := range group.List {
			offset := file.Offset(comment.Pos())
			if offset < declEnd {
				continue
			}
			// A newline or intervening token ends ownership of the trailing span.
			if strings.Trim(s.Text[end:offset], " \t\r") != "" {
				return start, end
			}
			if end == declEnd {
				start = offset
			}
			end = goRawCommentEnd(s.Text, offset)
		}
	}
	return start, end
}

func goRawCommentEnd(text string, start int) int {
	// ast.Comment.End uses the scanner's text, which can omit carriage returns.
	if text[start+1] == '*' {
		return start + 4 + strings.Index(text[start+2:], "*/")
	}
	if newline := strings.IndexByte(text[start:], '\n'); newline >= 0 {
		return start + newline
	}
	return len(text)
}

func (s goSource) collision(helperName string, tests []string, imports []goSourceImport) string {
	bodyNames := map[string]bool{helperName: true, "nil": true, "false": true, "new": true}
	testNames := map[string]bool{}
	if len(tests) > 0 {
		testNames = map[string]bool{
			"true": true, "string": true, "any": true, "testing": true, "t": true,
			"examples": true, "ex": true, "recv": true,
		}
		for _, name := range tests {
			testNames[name] = true
		}
	}
	reserved := func(name string) bool {
		return bodyNames[name] || name == "panic" || testNames[name] ||
			(len(tests) > 0 && len(name) > 1 && name[0] == 'a' && strings.Trim(name[1:], "0123456789") == "")
	}

	first := ""
	record := func(name string) {
		if first == "" || name < first {
			first = name
		}
	}
	for name := range s.Declared {
		if reserved(name) {
			record(name)
		}
	}
	for _, binding := range imports {
		if binding.Name == "_" || (binding.Name == "testing" && binding.Path == "testing") {
			continue
		}
		if reserved(binding.Name) {
			record(binding.Name)
		}
	}
	for _, decl := range s.File.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		if fn.Type.TypeParams != nil {
			for _, field := range fn.Type.TypeParams.List {
				for _, name := range field.Names {
					if bodyNames[name.Name] {
						record(name.Name)
					}
				}
			}
		}
		if fn.Recv != nil {
			_, names := goReceiverBindings(fn)
			for _, name := range names {
				if bodyNames[name] {
					record(name)
				}
			}
		}
	}
	return first
}
