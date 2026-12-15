// Package store holds the derived system graph index.
package store

import "time"

// NodeKind identifies the kind of a graph node.
type NodeKind string

// Supported graph node kinds.
const (
	KindModule  NodeKind = "module"
	KindPackage NodeKind = "package"
	KindFile    NodeKind = "file"
	KindSymbol  NodeKind = "symbol"
	KindTest    NodeKind = "test"
)

// EdgeKind identifies the relationship represented by an edge.
type EdgeKind string

// Supported graph edge kinds.
const (
	EdgeContains   EdgeKind = "contains"
	EdgeDefines    EdgeKind = "defines"
	EdgeReferences EdgeKind = "references"
	EdgeCalls      EdgeKind = "calls"
	EdgeImports    EdgeKind = "imports"
	EdgeImplements EdgeKind = "implements"
	EdgeCoveredBy  EdgeKind = "covered_by"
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

// Edge query directions.
const (
	Out Direction = iota
	In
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
