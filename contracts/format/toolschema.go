// Package format embeds the JSON Schema definitions for Purser's contract and tool formats.
package format

import _ "embed"

// ToolSchema is the embedded JSON Schema for tool contracts.
//
//go:embed tool-contract-v1.schema.json
var ToolSchema []byte
