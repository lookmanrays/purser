package store

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxJSONInt = 9007199254740991

func validateBatch(b Batch, m Meta) error {
	if y := m.UpdatedAt.UTC().Year(); !utf8.ValidString(m.GitCommit) || m.GitCommit == "" || (m.Mode != "full" && m.Mode != "incremental") || m.Indexers == nil || m.AffectedFiles < 0 || m.AffectedFiles > maxJSONInt || y < 0 || y > 9999 || slices.ContainsFunc(m.Indexers, func(x Indexer) bool {
		return !validUTF8(x.Name, x.Version) || strings.IndexFunc(x.Name, nonblank) < 0 || strings.IndexFunc(x.Version, nonblank) < 0
	}) {
		return fmt.Errorf("invalid_meta: invalid metadata %+v", m)
	}
	if slices.ContainsFunc(b.Files, func(f string) bool { return !utf8.ValidString(f) || !hasPatternPrefix(f, "file:") }) {
		return fmt.Errorf("invalid_node: invalid file selector")
	}
	seenIDs, seenEdges := make(map[string]bool, len(b.Nodes)), make(map[[3]string]bool, len(b.Edges))
	for i, n := range b.Nodes {
		if err := validateNode(n, seenIDs); err != nil {
			return fmt.Errorf("invalid_node: node[%d] %q: %w", i, n.ID, err)
		}
	}
	for i, e := range b.Edges {
		k := [3]string{e.From, string(e.Kind), e.To}
		if !validUTF8(e.From, e.To, e.Source) || e.From == "" || e.To == "" || e.Source == "" || !slices.Contains([]EdgeKind{EdgeContains, EdgeDefines, EdgeReferences, EdgeCalls, EdgeImports, EdgeImplements, EdgeCoveredBy}, e.Kind) || e.Weight < 0 || e.Weight > maxJSONInt || seenEdges[k] {
			return fmt.Errorf("invalid_edge: edge[%d] (%q -> %q)", i, e.From, e.To)
		}
		seenEdges[k] = true
	}
	return nil
}

func validateNode(n Node, seen map[string]bool) error {
	if seen[n.ID] {
		return fmt.Errorf("duplicate node id")
	}
	seen[n.ID] = true
	prefixes := map[NodeKind]string{KindModule: "mod:", KindPackage: "pkg:", KindFile: "file:", KindSymbol: "sym:", KindTest: "test:"}
	if p, ok := prefixes[n.Kind]; !validUTF8(n.ID, n.Name, n.Path, n.Signature, n.Doc, n.Error, n.Owner) || !ok || !hasPatternPrefix(n.ID, p) || (n.Lang != "go" && n.Lang != "typescript") || n.Name == "" || !slices.Contains([]string{"scip", "syntax", "lsp", "coverage"}, n.Source) {
		return fmt.Errorf("invalid core fields or UTF-8 on %q (%s)", n.ID, n.Kind)
	}
	if n.Path != "" && (strings.ContainsRune(n.Path, '\\') || strings.IndexByte(n.Path, 0) >= 0 || slices.ContainsFunc(strings.Split(n.Path, "/"), func(s string) bool { return s == "" || s == "." || s == ".." })) {
		return fmt.Errorf("invalid relative path %q", n.Path)
	}
	if r := n.Range; r != nil && (r.StartLine < 1 || r.StartLine > maxJSONInt || r.EndLine < 1 || r.EndLine > maxJSONInt || r.StartCol < 0 || r.StartCol > maxJSONInt || r.EndCol < 0 || r.EndCol > maxJSONInt) {
		return fmt.Errorf("range out of bounds: %+v", *r)
	}
	if (n.SymbolKind != "" && (n.Kind != KindSymbol || !slices.Contains([]string{"function", "method", "type", "interface", "field", "const", "var", "class", "enum"}, n.SymbolKind))) || (n.ContentSHA256 != "" && (n.Kind != KindFile || len(n.ContentSHA256) != 64 || strings.IndexFunc(n.ContentSHA256, func(r rune) bool { return (r < '0' || r > '9') && (r < 'a' || r > 'f') }) >= 0)) || (n.Error != "" && n.Kind != KindFile) {
		return fmt.Errorf("invalid symbol_kind, content_sha256, or error on %q", n.ID)
	}
	if isC := n.Kind == KindModule || n.Kind == KindPackage; (isC && n.Owner != "") || (!isC && !hasPatternPrefix(n.Owner, "file:")) {
		return fmt.Errorf("invalid owner %q for %s", n.Owner, n.Kind)
	}
	return nil
}

func hasPatternPrefix(s, p string) bool {
	return strings.HasPrefix(s, p) && len(s) > len(p) && s[len(p)] != '\n'
}

func validUTF8(ss ...string) bool {
	return !slices.ContainsFunc(ss, func(s string) bool { return !utf8.ValidString(s) })
}

func nonblank(r rune) bool { return !unicode.IsSpace(r) && (r < 0x1c || r > 0x1f) }
