package store

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxJSONInt = 9007199254740991

var (
	nodePrefixes     = map[NodeKind]string{KindModule: "mod:", KindPackage: "pkg:", KindFile: "file:", KindSymbol: "sym:", KindTest: "test:"}
	validSources     = []string{"scip", "syntax", "lsp", "coverage"}
	validSymbolKinds = []string{"function", "method", "type", "interface", "field", "const", "var", "class", "enum"}
	validEdgeKinds   = []EdgeKind{EdgeContains, EdgeDefines, EdgeReferences, EdgeCalls, EdgeImports, EdgeImplements, EdgeCoveredBy}
)

func validateBatch(b Batch, m Meta) error {
	if !utf8.ValidString(m.GitCommit) || m.GitCommit == "" || (m.Mode != "full" && m.Mode != "incremental") || m.Indexers == nil || m.AffectedFiles < 0 || m.AffectedFiles > maxJSONInt ||
		slices.ContainsFunc(m.Indexers, func(x Indexer) bool {
			return !validUTF8(x.Name, x.Version) || strings.IndexFunc(x.Name, nonblank) < 0 || strings.IndexFunc(x.Version, nonblank) < 0
		}) {
		return fmt.Errorf("invalid_meta: invalid metadata %+v", m)
	}
	if slices.ContainsFunc(b.Files, func(f string) bool { return !utf8.ValidString(f) || !strings.HasPrefix(f, "file:") || len(f) <= 5 }) {
		return fmt.Errorf("invalid_node: invalid file selector in batch")
	}
	seenIDs, seenEdges := make(map[string]struct{}, len(b.Nodes)), make(map[[3]string]struct{}, len(b.Edges))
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
		k := [3]string{e.From, string(e.Kind), e.To}
		if !validUTF8(e.From, e.To, e.Source) || e.From == "" || e.To == "" || e.Source == "" || !slices.Contains(validEdgeKinds, e.Kind) || e.Weight < 0 || e.Weight > maxJSONInt {
			return fmt.Errorf("invalid_edge: edge[%d] (%q -> %q)", i, e.From, e.To)
		}
		if _, dup := seenEdges[k]; dup {
			return fmt.Errorf("invalid_edge: duplicate edge (%q, %q, %q)", e.From, e.Kind, e.To)
		}
		seenEdges[k] = struct{}{}
	}
	return nil
}

func validateNode(n Node) error {
	if p, ok := nodePrefixes[n.Kind]; !validUTF8(n.ID, n.Name, n.Path, n.Signature, n.Doc, n.Error, n.Owner) || !ok || !strings.HasPrefix(n.ID, p) || len(n.ID) <= len(p) || (n.Lang != "go" && n.Lang != "typescript") || n.Name == "" || !slices.Contains(validSources, n.Source) {
		return fmt.Errorf("invalid core fields or UTF-8 on %q (%s)", n.ID, n.Kind)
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
	if isC := n.Kind == KindModule || n.Kind == KindPackage; (n.Error != "" && n.Kind != KindFile) || (isC && n.Owner != "") || (!isC && (!strings.HasPrefix(n.Owner, "file:") || len(n.Owner) <= 5)) {
		return fmt.Errorf("invalid owner %q or error for %s", n.Owner, n.Kind)
	}
	return nil
}

func validUTF8(ss ...string) bool {
	return !slices.ContainsFunc(ss, func(s string) bool { return !utf8.ValidString(s) })
}

func nonblank(r rune) bool { return !unicode.IsSpace(r) && (r < 0x1c || r > 0x1f) }
