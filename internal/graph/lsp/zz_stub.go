// Package lsp provides language-server queries and rename previews.
package lsp

import (
	"encoding/json"
	"time"
)

var unimplemented = func() { panic("unimplemented: P2-04a") }

// Location identifies a path and a range with byte columns.
type Location struct {
	Path  string
	Range struct{ StartLine, StartCol, EndLine, EndCol int } // byte columns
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
	Kind     string // see SymbolKind
	Location Location
}

// Error is every error the client returns; callers use errors.As.
type Error struct {
	Code    string // timeout, server_crashed, server_error or rename_rejected
	RPCCode int    // server_error: the JSON-RPC error code; 0 otherwise
	Message string // server_error: the JSON-RPC message; otherwise a description
}

// Error returns a description of the client error.
func (*Error) Error() string { unimplemented(); return "" }

// SymbolKind maps an LSP SymbolKind number to Symbol.Kind.
func SymbolKind(_ int) string { unimplemented(); return "" }

// Config selects the server command, workspace and call timeout.
type Config struct {
	Command []string // e.g. ["gopls"] or ["typescript-language-server", "--stdio"]
	Root    string
	Timeout time.Duration
}

type lspPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type lspRange struct {
	Start lspPosition `json:"start"`
	End   lspPosition `json:"end"`
}

type lineCache struct{ files map[string][]string }

func newLineCache() *lineCache { unimplemented(); return nil }

func (*lineCache) toLSPPosition(_ string, _, _ int) (lspPosition, error) {
	unimplemented()
	return lspPosition{}, nil
}

func (*lineCache) fromLSPRange(_ string, _ lspRange) struct{ StartLine, StartCol, EndLine, EndCol int } {
	unimplemented()
	return struct{ StartLine, StartCol, EndLine, EndCol int }{}
}

func resolvePath(_, _ string) string                    { unimplemented(); return "" }
func pathToURI(_ string) string                         { unimplemented(); return "" }
func uriToPath(_ string) string                         { unimplemented(); return "" }
func languageID(_ string) string                        { unimplemented(); return "" }
func byteToUTF16(_ string, _ int) int                   { unimplemented(); return 0 }
func utf16ToByte(_ string, _ int) int                   { unimplemented(); return 0 }
func decodeHover(_ json.RawMessage) (string, error)     { unimplemented(); return "", nil }
func isPrepareRenameOK(_ json.RawMessage) (bool, error) { unimplemented(); return false, nil }
func supportsPrepareRename(_ json.RawMessage) bool      { unimplemented(); return false }

func decodeLocations(_ json.RawMessage, _ *lineCache) ([]Location, error) {
	unimplemented()
	return nil, nil
}

func decodeSymbols(_ json.RawMessage, _ *lineCache) ([]Symbol, error) {
	unimplemented()
	return nil, nil
}

func decodeWorkspaceEdit(_ json.RawMessage, _ *lineCache) ([]Edit, error) {
	unimplemented()
	return nil, nil
}
