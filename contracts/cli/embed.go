// Package cli embeds the JSON Schema definitions for Purser's CLI replies.
package cli

import "embed"

// FS embeds all JSON Schema files in contracts/cli.
//
//go:embed *.schema.json
var FS embed.FS
