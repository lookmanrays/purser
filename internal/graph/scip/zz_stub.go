// Package scip runs SCIP indexers and translates their output to graph batches.
package scip

import (
	"context"

	"github.com/lookmanrays/purser/internal/graph/store"
)

var unimplemented = func() { panic("unimplemented: P2-02") }

// Lang selects the indexer's source language.
type Lang string

const (
	// Go selects scip-go.
	Go Lang = "go"
	// TypeScript selects scip-typescript.
	TypeScript Lang = "typescript"
)

// Tool describes an indexer found on PATH.
type Tool struct {
	Name               string
	Version            string
	SupportsPackageSet bool
}

// Detect finds and describes the indexer for a language.
func Detect(_ Lang) (Tool, error) {
	unimplemented()
	return Tool{}, nil
}

// Run indexes a repository and returns the path of the emitted index.
func Run(_ context.Context, _ string, _ Lang, _ []string) (string, error) {
	unimplemented()
	return "", nil
}

// Load reads an index and prepares graph batches and indexer metadata.
func Load(_, _ string, _ map[string]bool) ([]store.Batch, store.Indexer, error) {
	unimplemented()
	return nil, store.Indexer{}, nil
}
