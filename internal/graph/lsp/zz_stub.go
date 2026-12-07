// Package lsp provides language-server queries and rename previews.
package lsp

import (
	"context"
	"time"
)

var unimplemented = func() { panic("unimplemented: P2-04") }

// Location identifies a path and a range with byte columns.
type Location struct {
	Path  string
	Range struct{ StartLine, StartCol, EndLine, EndCol int }
}

// Edit describes a proposed replacement in a file.
type Edit struct {
	Path    string
	Range   struct{ StartLine, StartCol, EndLine, EndCol int }
	NewText string
}

// Symbol describes a workspace symbol.
type Symbol struct {
	Name     string
	Kind     string
	Location Location
}

// Error is an error returned by the client.
type Error struct {
	Code    string
	RPCCode int
	Message string
}

// Error returns a description of the client error.
func (e *Error) Error() string { unimplemented(); return "" }

// SymbolKind maps an LSP symbol kind to its string name.
func SymbolKind(_ int) string { unimplemented(); return "" }

// Config selects the server command, workspace and call timeout.
type Config struct {
	Command []string
	Root    string
	Timeout time.Duration
}

// Client provides queries for a language server.
type Client struct{}

// Start configures a language-server client.
func Start(_ context.Context, _ Config) (*Client, error) { unimplemented(); return nil, nil }

// Definition finds the definitions at a position.
func (c *Client) Definition(_ context.Context, _ string, _, _ int) ([]Location, error) {
	unimplemented()
	return nil, nil
}

// References finds the references at a position.
func (c *Client) References(_ context.Context, _ string, _, _ int, _ bool) ([]Location, error) {
	unimplemented()
	return nil, nil
}

// Hover returns the hover text at a position.
func (c *Client) Hover(_ context.Context, _ string, _, _ int) (string, error) {
	unimplemented()
	return "", nil
}

// WorkspaceSymbols finds workspace symbols matching a query.
func (c *Client) WorkspaceSymbols(_ context.Context, _ string) ([]Symbol, error) {
	unimplemented()
	return nil, nil
}

// Rename previews the edits for a rename.
func (c *Client) Rename(_ context.Context, _ string, _, _ int, _ string) ([]Edit, error) {
	unimplemented()
	return nil, nil
}

// Close shuts down the client.
func (c *Client) Close() error { unimplemented(); return nil }
