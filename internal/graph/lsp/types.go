// Package lsp provides language-server queries and rename previews.
package lsp

import (
	"fmt"
	"time"
)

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
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.RPCCode != 0 {
		return fmt.Sprintf("lsp %s (%d): %s", e.Code, e.RPCCode, e.Message)
	}
	return fmt.Sprintf("lsp %s: %s", e.Code, e.Message)
}

var symbolKinds = [...]string{
	1: "file", 2: "module", 3: "namespace", 4: "package", 5: "class",
	6: "method", 7: "field", 8: "field", 9: "method", 10: "enum",
	11: "interface", 12: "function", 13: "var", 14: "const", 15: "string",
	16: "number", 17: "boolean", 18: "array", 19: "object", 20: "key",
	21: "null", 22: "const", 23: "type", 24: "event", 25: "operator",
	26: "type_parameter",
}

// SymbolKind maps an LSP SymbolKind number to Symbol.Kind.
func SymbolKind(n int) string {
	if n >= 1 && n < len(symbolKinds) {
		if name := symbolKinds[n]; name != "" {
			return name
		}
	}
	return "unknown"
}

// Config selects the server command, workspace and call timeout.
type Config struct {
	Command []string // e.g. ["gopls"] or ["typescript-language-server", "--stdio"]
	Root    string
	Timeout time.Duration
}

func clientError(code, msg string) *Error {
	if msg == "" {
		msg = code
	}
	return &Error{Code: code, Message: msg}
}
