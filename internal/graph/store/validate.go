package store

import (
	"fmt"
	"slices"
	"strings"
)

const maxJSONInt = 9007199254740991

var (
	nodePrefixes     = map[NodeKind]string{KindModule: "mod:", KindPackage: "pkg:", KindFile: "file:", KindSymbol: "sym:", KindTest: "test:"}
	validSources     = []string{"scip", "syntax", "lsp", "coverage"}
	validSymbolKinds = []string{"function", "method", "type", "interface", "field", "const", "var", "class", "enum"}
	validEdgeKinds   = []EdgeKind{EdgeContains, EdgeDefines, EdgeReferences, EdgeCalls, EdgeImports, EdgeImplements, EdgeCoveredBy}
)

func validateBatch(b Batch) error {
	for i, f := range b.Files {
		if !strings.HasPrefix(f, "file:") || len(f) <= len("file:") {
			return fmt.Errorf("invalid_node: files[%d] %q must have file: prefix", i, f)
		}
	}
	seenIDs := make(map[string]struct{}, len(b.Nodes))
	for i, n := range b.Nodes {
		if err := validateNode(n); err != nil {
			return fmt.Errorf("invalid_node: node[%d] %q: %w", i, n.ID, err)
		}
		if _, dup := seenIDs[n.ID]; dup {
			return fmt.Errorf("invalid_node: duplicate node id %q", n.ID)
		}
		seenIDs[n.ID] = struct{}{}
	}
	for i, e := range b.Edges {
		if e.From == "" || e.To == "" || e.Source == "" || !slices.Contains(validEdgeKinds, e.Kind) || e.Weight < 0 || e.Weight > maxJSONInt {
			return fmt.Errorf("invalid_edge: edge[%d] (%q -> %q, kind=%q, weight=%d)", i, e.From, e.To, e.Kind, e.Weight)
		}
	}
	return nil
}

func validateNode(n Node) error {
	if p, ok := nodePrefixes[n.Kind]; !ok || !strings.HasPrefix(n.ID, p) || len(n.ID) <= len(p) {
		return fmt.Errorf("invalid kind %q or id %q", n.Kind, n.ID)
	}
	if (n.Lang != "go" && n.Lang != "typescript") || n.Name == "" || !slices.Contains(validSources, n.Source) {
		return fmt.Errorf("invalid lang %q, name %q, or source %q", n.Lang, n.Name, n.Source)
	}
	if n.Path != "" && (strings.ContainsRune(n.Path, '\\') || strings.IndexByte(n.Path, 0) >= 0 || slices.ContainsFunc(strings.Split(n.Path, "/"), func(s string) bool { return s == "" || s == "." || s == ".." })) {
		return fmt.Errorf("invalid relative path %q", n.Path)
	}
	if r := n.Range; r != nil && (r.StartLine < 1 || r.StartLine > maxJSONInt || r.EndLine < 1 || r.EndLine > maxJSONInt || r.StartCol < 0 || r.StartCol > maxJSONInt || r.EndCol < 0 || r.EndCol > maxJSONInt) {
		return fmt.Errorf("range out of bounds: %+v", *r)
	}
	if n.SymbolKind != "" && (n.Kind != KindSymbol || !slices.Contains(validSymbolKinds, n.SymbolKind)) {
		return fmt.Errorf("invalid symbol_kind %q for %s", n.SymbolKind, n.Kind)
	}
	if n.ContentSHA256 != "" && (n.Kind != KindFile || len(n.ContentSHA256) != 64 || strings.IndexFunc(n.ContentSHA256, func(r rune) bool { return (r < '0' || r > '9') && (r < 'a' || r > 'f') }) >= 0) {
		return fmt.Errorf("invalid content_sha256 %q for %s", n.ContentSHA256, n.Kind)
	}
	if n.Error != "" && n.Kind != KindFile {
		return fmt.Errorf("error only allowed on file nodes")
	}
	if isC := n.Kind == KindModule || n.Kind == KindPackage; (isC && n.Owner != "") || (!isC && (!strings.HasPrefix(n.Owner, "file:") || len(n.Owner) <= len("file:"))) {
		return fmt.Errorf("invalid owner %q for %s", n.Owner, n.Kind)
	}
	return nil
}
