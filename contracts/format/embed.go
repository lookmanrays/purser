// Package format embeds the v1 contract JSON Schema.
package format

import _ "embed"

// ContractV1Schema holds the raw JSON Schema for contract format v1.
//
//go:embed contract-v1.schema.json
var ContractV1Schema []byte
