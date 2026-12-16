// Package stubs contains the declarations for contract stub generation.
package stubs

import (
	"go/ast"
	"go/token"
)

type goSource struct {
	// Text is the normalized, wrapped Go source.
	Text string
	// Set maps AST positions to offsets in Text.
	Set *token.FileSet
	// File is the parsed AST.
	File *ast.File
	// Declared indexes package-scope declarations.
	Declared map[string]bool
	// Functions indexes functions and methods by contract name.
	Functions map[string]*ast.FuncDecl
}

type goSourceImport struct {
	// Name is the retained file binding.
	Name string
	// Path is the import path of that binding.
	Path string
}

type goSourceError struct {
	// Code identifies the source error.
	Code string
	// Detail describes the offending source.
	Detail string
}

// Error describes the source error.
func (*goSourceError) Error() string { unimplemented(); return "" }

var unimplemented = func() { panic("unimplemented: P3-06a") }

func parseGoSource(_, _ string) (goSource, error) { unimplemented(); return goSource{}, nil }

func (goSource) declarationText(_ *ast.GenDecl) string { unimplemented(); return "" }

func (goSource) trailingText(_ ast.Decl) string { unimplemented(); return "" }

func (goSource) collision(_ string, _ []string, _ []goSourceImport) string {
	unimplemented()
	return ""
}
