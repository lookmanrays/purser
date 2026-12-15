// Package syntax extracts graph declarations and imports from source files.
package syntax

import (
	"context"

	"github.com/lookmanrays/purser/internal/graph/store"
)

var unimplemented = func() { panic("unimplemented: P2-03") }

// ExtractGo returns syntax batches for the Go files in a repository.
func ExtractGo(_ string, _ []string) ([]store.Batch, error) {
	unimplemented()
	return nil, nil
}

// ExtractTS returns syntax batches for the TypeScript files in a repository.
func ExtractTS(_ context.Context, _ string, _ []string) ([]store.Batch, error) {
	unimplemented()
	return nil, nil
}
