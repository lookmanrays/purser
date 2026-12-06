// Package store holds the derived system graph index.
package store

import "time"

var unimplemented = func() { panic("unimplemented: P2-01") }

// NodeKind identifies the kind of a graph node.
type NodeKind string

const (
	// KindModule identifies a module.
	KindModule NodeKind = "module"
	// KindPackage identifies a package.
	KindPackage NodeKind = "package"
	// KindFile identifies a source file.
	KindFile NodeKind = "file"
	// KindSymbol identifies a source symbol.
	KindSymbol NodeKind = "symbol"
	// KindTest identifies a test.
	KindTest NodeKind = "test"
)

// EdgeKind identifies the relationship represented by an edge.
type EdgeKind string

const (
	// EdgeContains links a container to a member.
	EdgeContains EdgeKind = "contains"
	// EdgeDefines links a file to a definition.
	EdgeDefines EdgeKind = "defines"
	// EdgeReferences links a reference to its target.
	EdgeReferences EdgeKind = "references"
	// EdgeCalls links a caller to a callee.
	EdgeCalls EdgeKind = "calls"
	// EdgeImports links an importer to an imported node.
	EdgeImports EdgeKind = "imports"
	// EdgeImplements links an implementation to an interface.
	EdgeImplements EdgeKind = "implements"
	// EdgeCoveredBy links a node to a test that covers it.
	EdgeCoveredBy EdgeKind = "covered_by"
)

// Range holds 1-based lines and 0-based byte columns.
type Range struct{ StartLine, StartCol, EndLine, EndCol int }

// Node is a stored graph entity.
type Node struct {
	ID            string   `json:"id"`
	Kind          NodeKind `json:"kind"`
	SymbolKind    string   `json:"symbol_kind,omitempty"`
	Lang          string   `json:"lang"`
	Name          string   `json:"name"`
	Path          string   `json:"path,omitempty"`
	Range         *Range   `json:"range,omitempty"`
	Signature     string   `json:"signature,omitempty"`
	Doc           string   `json:"doc,omitempty"`
	Exported      bool     `json:"exported"`
	ContentSHA256 string   `json:"content_sha256,omitempty"`
	Source        string   `json:"source"`
	Error         string   `json:"error,omitempty"`
	Owner         string   `json:"owner"`
}

// Edge is a typed relationship between graph node IDs.
type Edge struct {
	From   string   `json:"from"`
	To     string   `json:"to"`
	Kind   EdgeKind `json:"kind"`
	Source string   `json:"source"`
	Weight int      `json:"weight"`
}

// Indexer identifies the tool and version used for indexing.
type Indexer struct{ Name, Version string }

// Meta describes the update that produced the stored index.
type Meta struct {
	GitCommit     string
	Mode          string
	Indexers      []Indexer
	AffectedFiles int
	UpdatedAt     time.Time
}

// Batch replaces nodes owned by its Files and writes its Nodes and Edges.
type Batch struct {
	Files []string
	Nodes []Node
	Edges []Edge
}

// Direction selects outgoing or incoming edges.
type Direction int

const (
	// Out selects outgoing edges.
	Out Direction = iota
	// In selects incoming edges.
	In
	// Both selects outgoing and incoming edges.
	Both
)

// Query specifies filters for a node lookup.
type Query struct {
	Name       string
	NamePrefix string
	Kind       NodeKind
	Lang       string
	PathPrefix string
	Limit      int
}

// Subgraph is a bounded neighborhood around a node.
type Subgraph struct {
	Nodes     []Node
	Edges     []Edge
	Truncated bool
}

// Stats counts graph entities and dangling edges.
type Stats struct {
	Nodes    map[NodeKind]int
	Edges    map[EdgeKind]int
	Dangling int
}

// Store holds the derived graph index.
type Store struct{}

// Open opens the graph store at the given path.
func Open(_ string) (*Store, error) { unimplemented(); return nil, nil }

// Close closes the graph store.
func (s *Store) Close() error { unimplemented(); return nil }

// Replace atomically replaces the batch's file-owned content and writes metadata.
func (s *Store) Replace(_ Batch, _ Meta) error { unimplemented(); return nil }

// Node looks up a node by ID.
func (s *Store) Node(_ string) (Node, bool, error) { unimplemented(); return Node{}, false, nil }

// Find returns nodes matching the query.
func (s *Store) Find(_ Query) ([]Node, error) { unimplemented(); return nil, nil }

// Edges returns the selected incoming or outgoing edges of a node.
func (s *Store) Edges(_ string, _ Direction, _ ...EdgeKind) ([]Edge, error) {
	unimplemented()
	return nil, nil
}

// Neighbors returns a bounded breadth-first neighborhood.
func (s *Store) Neighbors(_ string, _ []EdgeKind, _, _ int) (Subgraph, error) {
	unimplemented()
	return Subgraph{}, nil
}

// Interface returns a package's exported signatures.
func (s *Store) Interface(_ string) ([]Node, error) { unimplemented(); return nil, nil }

// DropDangling removes dangling edges.
func (s *Store) DropDangling() (int, error) { unimplemented(); return 0, nil }

// Meta returns metadata for the current index.
func (s *Store) Meta() (Meta, error) { unimplemented(); return Meta{}, nil }

// Stats returns graph entity and dangling edge counts.
func (s *Store) Stats() (Stats, error) { unimplemented(); return Stats{}, nil }

// Digest returns the SHA-256 of the canonical node and edge row stream.
func (s *Store) Digest() (string, error) { unimplemented(); return "", nil }
