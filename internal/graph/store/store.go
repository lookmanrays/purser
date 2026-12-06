package store

import (
	"cmp"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	_ "modernc.org/sqlite" // Register sqlite driver.
)

const danglingPred = `NOT EXISTS (SELECT 1 FROM nodes n WHERE n.id = edges.from_id) OR NOT EXISTS (SELECT 1 FROM nodes n WHERE n.id = edges.to_id)`
const maxJSONInt = 9007199254740991

var errStop = errors.New("stop")

// Store holds the derived graph index.
type Store struct{ db *sql.DB }

func unavail(op string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("unavailable: %s: %w", op, err)
}

func resolveAbs(p string, links int, leaf, inSym bool) (string, error) {
	if links > 255 {
		return "", syscall.ELOOP
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	parent, seg := filepath.Split(strings.TrimRight(p, string(filepath.Separator)))
	if seg == ".." || (inSym && !leaf) {
		return "", os.ErrNotExist
	}
	r, err := resolveAbs(parent, links, false, inSym)
	if err != nil || seg == "." {
		return r, err
	}
	next := filepath.Join(r, seg)
	if fi, err := os.Lstat(next); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		if !leaf {
			return "", os.ErrNotExist
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", err
		}
		if _, tb := filepath.Split(target); tb == "" || tb == "." || tb == ".." {
			return "", fmt.Errorf("invalid store path %q", p)
		}
		if !filepath.IsAbs(target) {
			target = r + string(filepath.Separator) + target
		}
		return resolveAbs(target, links+1, true, true)
	}
	return next, nil
}

func resolvePath(p string) (string, error) {
	if !filepath.IsAbs(p) {
		wd, err := syscall.Getwd()
		if err != nil {
			return "", err
		}
		p = wd + string(filepath.Separator) + p
	}
	return resolveAbs(p, 0, true, false)
}

// Open opens the graph store at the given path.
func Open(path string) (*Store, error) {
	path = cmp.Or(path, ".purser/graph.db")
	dsn := ":memory:?_pragma=busy_timeout(5000)&_pragma=foreign_keys(OFF)"
	if path != ":memory:" {
		var abs string
		var err error
		if _, base := filepath.Split(path); strings.IndexByte(path, 0) >= 0 || base == "" || base == "." || base == ".." {
			err = fmt.Errorf("invalid store path %q", path)
		} else if abs, err = resolvePath(path); err == nil {
			if fi, serr := os.Stat(abs); serr == nil && !fi.Mode().IsRegular() {
				err = fmt.Errorf("invalid store path %q", path)
			} else {
				err = os.MkdirAll(filepath.Dir(abs), 0o755)
			}
		}
		if err != nil {
			return nil, unavail("prepare store path", err)
		}
		dsn = (&url.URL{Scheme: "file", Path: "/" + strings.TrimLeft(filepath.ToSlash(abs), "/"), RawQuery: "_pragma=busy_timeout(5000)&_pragma=foreign_keys(OFF)"}).String()
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, unavail("open sqlite", err)
	}
	db.SetMaxOpenConns(1)
	if path != ":memory:" {
		var mode string
		if err := db.QueryRow(`PRAGMA journal_mode=WAL`).Scan(&mode); err != nil || mode != "wal" {
			_ = db.Close()
			return nil, unavail("enable WAL", cmp.Or(err, fmt.Errorf("journal_mode=%q", mode)))
		}
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS nodes (id TEXT PRIMARY KEY, kind TEXT NOT NULL, lang TEXT NOT NULL, name TEXT NOT NULL, path TEXT NOT NULL DEFAULT '', exported INTEGER NOT NULL DEFAULT 0, has_sig INTEGER NOT NULL DEFAULT 0, owner TEXT NOT NULL DEFAULT '', raw BLOB NOT NULL); CREATE INDEX IF NOT EXISTS idx_nodes_name ON nodes(name); CREATE INDEX IF NOT EXISTS idx_nodes_path ON nodes(path); CREATE INDEX IF NOT EXISTS idx_nodes_owner ON nodes(owner); CREATE TABLE IF NOT EXISTS edges (from_id TEXT NOT NULL, to_id TEXT NOT NULL, kind TEXT NOT NULL, source TEXT NOT NULL, weight INTEGER NOT NULL, PRIMARY KEY (from_id, kind, to_id)); CREATE INDEX IF NOT EXISTS idx_edges_from_kind ON edges(from_id, kind); CREATE INDEX IF NOT EXISTS idx_edges_to_kind ON edges(to_id, kind, from_id); CREATE TABLE IF NOT EXISTS meta (id INTEGER PRIMARY KEY CHECK (id = 1), raw BLOB NOT NULL);`); err != nil {
		_ = db.Close()
		return nil, unavail("init store", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) openDB() (*sql.DB, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("unavailable: store is closed")
	}
	return s.db, nil
}

func (s *Store) withTx(fn func(*sql.Tx) error) error {
	db, err := s.openDB()
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return unavail("begin tx", err)
	}
	defer func() { _ = tx.Rollback() }()
	return fn(tx)
}

// Close closes the graph store.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return unavail("close sqlite", s.db.Close())
}

// Replace atomically replaces the batch's file-owned content and writes metadata.
func (s *Store) Replace(b Batch, m Meta) error {
	if err := validateBatch(b, m); err != nil {
		return err
	}
	m.UpdatedAt = m.UpdatedAt.UTC()
	metaRaw, err := json.Marshal(m)
	if err != nil {
		return unavail("marshal meta", err)
	}
	return s.withTx(func(tx *sql.Tx) error {
		for chunk := range slices.Chunk(b.Files, 500) {
			ph, args := strings.Repeat(",?", len(chunk))[1:], make([]any, len(chunk))
			for i, f := range chunk {
				args[i] = f
			}
			for _, q := range []string{`DELETE FROM edges WHERE from_id IN (SELECT id FROM nodes WHERE owner != '' AND owner IN (` + ph + `))`, `DELETE FROM nodes WHERE owner != '' AND owner IN (` + ph + `)`} {
				if _, err := tx.Exec(q, args...); err != nil {
					return unavail("delete owned", err)
				}
			}
		}
		if err := writeNodes(tx, b.Nodes); err != nil {
			return err
		}
		if err := writeEdges(tx, b.Edges); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO meta (id, raw) VALUES (1, ?) ON CONFLICT(id) DO UPDATE SET raw=excluded.raw`, metaRaw); err != nil {
			return unavail("write metadata", err)
		}
		return unavail("commit replace", tx.Commit())
	})
}

func writeNodes(tx *sql.Tx, nodes []Node) error {
	const insSQL = `INSERT INTO nodes (id, kind, lang, name, path, exported, has_sig, owner, raw) VALUES (?,?,?,?,?,?,?,?,?)`
	ins, err := tx.Prepare(insSQL)
	if err != nil {
		return unavail("prepare nodes", err)
	}
	defer func() { _ = ins.Close() }()
	for _, n := range nodes {
		raw, err := json.Marshal(n)
		if err != nil {
			return unavail("marshal node", err)
		}
		args := []any{n.ID, string(n.Kind), n.Lang, n.Name, n.Path, n.Exported, n.Signature != "", n.Owner, raw}
		if n.Owner == "" {
			_, err = tx.Exec(insSQL+` ON CONFLICT(id) DO UPDATE SET kind=excluded.kind, lang=excluded.lang, name=excluded.name, path=excluded.path, exported=excluded.exported, has_sig=excluded.has_sig, owner=excluded.owner, raw=excluded.raw`, args...)
		} else {
			if qerr := tx.QueryRow(`SELECT 1 FROM nodes WHERE id = ?`, n.ID).Scan(new(int)); qerr == nil {
				return fmt.Errorf("invalid_node: node %q collides with surviving node", n.ID)
			} else if !errors.Is(qerr, sql.ErrNoRows) {
				return unavail("check surviving node", qerr)
			}
			_, err = ins.Exec(args...)
		}
		if err != nil {
			return unavail("write node", err)
		}
	}
	return nil
}

func writeEdges(tx *sql.Tx, edges []Edge) error {
	for _, e := range edges {
		owner, src, w := "", "", 0
		if qerr := tx.QueryRow(`SELECT COALESCE(n.owner, 'x'), e.source, e.weight FROM edges e LEFT JOIN nodes n ON n.id = e.from_id WHERE e.from_id = ? AND e.kind = ? AND e.to_id = ?`, e.From, string(e.Kind), e.To).Scan(&owner, &src, &w); qerr == nil {
			if owner != "" || src != e.Source || w != e.Weight {
				return fmt.Errorf("invalid_edge: edge (%q, %q, %q) conflicts with surviving edge", e.From, e.Kind, e.To)
			}
			continue
		} else if !errors.Is(qerr, sql.ErrNoRows) {
			return unavail("check surviving edge", qerr)
		}
		if _, err := tx.Exec(`INSERT INTO edges (from_id, to_id, kind, source, weight) VALUES (?,?,?,?,?)`, e.From, e.To, string(e.Kind), e.Source, e.Weight); err != nil {
			return unavail("insert edge", err)
		}
	}
	return nil
}

// DropDangling removes dangling edges.
func (s *Store) DropDangling() (int, error) {
	db, err := s.openDB()
	if err != nil {
		return 0, err
	}
	res, err := db.Exec(`DELETE FROM edges WHERE ` + danglingPred)
	var n int64
	if err == nil {
		n, err = res.RowsAffected()
	}
	return int(n), unavail("drop dangling edges", err)
}

// Meta returns metadata for the current index.
func (s *Store) Meta() (Meta, error) {
	m, ok, err := queryJSONRow[Meta](s, `SELECT raw FROM meta WHERE id = 1`)
	if err == nil && ok {
		m.UpdatedAt = m.UpdatedAt.UTC()
	}
	return m, err
}

// Stats returns graph entity and dangling edge counts.
func (s *Store) Stats() (Stats, error) {
	st := Stats{Nodes: make(map[NodeKind]int), Edges: make(map[EdgeKind]int)}
	return st, s.withTx(func(tx *sql.Tx) error {
		return forEachRow(tx, `SELECT 'n', kind, COUNT(*) FROM nodes GROUP BY kind UNION ALL SELECT 'e', kind, COUNT(*) FROM edges GROUP BY kind UNION ALL SELECT 'd', '', COUNT(*) FROM edges WHERE `+danglingPred, nil, func(r *sql.Rows) error {
			tag, k, n := "", "", 0
			err := r.Scan(&tag, &k, &n)
			switch tag {
			case "n":
				st.Nodes[NodeKind(k)] = n
			case "e":
				st.Edges[EdgeKind(k)] = n
			default:
				st.Dangling = n
			}
			return err
		})
	})
}

// Digest returns the SHA-256 of the canonical node and edge row stream.
func (s *Store) Digest() (string, error) {
	h := sha256.New()
	err := s.withTx(func(tx *sql.Tx) error {
		if err := forEachRow(tx, `SELECT raw FROM nodes ORDER BY id COLLATE BINARY ASC`, nil, func(r *sql.Rows) error {
			var raw []byte
			err := r.Scan(&raw)
			_, _ = h.Write(append(raw, '\n'))
			return err
		}); err != nil {
			return err
		}
		return forEachRow(tx, `SELECT from_id, to_id, kind, source, weight FROM edges ORDER BY from_id COLLATE BINARY ASC, kind COLLATE BINARY ASC, to_id COLLATE BINARY ASC`, nil, func(r *sql.Rows) error {
			e, err := scanEdge(r)
			if err != nil {
				return err
			}
			wire, err := json.Marshal(e)
			_, _ = h.Write(append(wire, '\n'))
			return err
		})
	})
	return fmt.Sprintf("%x", h.Sum(nil)), err
}

type sqlQuerier interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

func resolveQuerier(q any) (sqlQuerier, error) {
	if st, ok := q.(*Store); ok {
		return st.openDB()
	}
	return q.(sqlQuerier), nil
}

func queryJSONRow[T any](q any, query string, args ...any) (out T, ok bool, err error) {
	qr, err := resolveQuerier(q)
	if err != nil {
		return out, false, err
	}
	var raw []byte
	if err = qr.QueryRow(query, args...).Scan(&raw); errors.Is(err, sql.ErrNoRows) {
		return out, false, nil
	} else if err != nil {
		return out, false, unavail("query row", err)
	}
	err = json.Unmarshal(raw, &out)
	return out, err == nil, unavail("decode row", err)
}

func forEachRow(q any, sqlStr string, args []any, fn func(*sql.Rows) error) error {
	qr, err := resolveQuerier(q)
	if err != nil {
		return err
	}
	rows, err := qr.Query(sqlStr, args...)
	if err != nil {
		return unavail("query rows", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := fn(rows); errors.Is(err, errStop) {
			return nil
		} else if err != nil {
			return unavail("process row", err)
		}
	}
	return unavail("iterate rows", rows.Err())
}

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
	prefixes := map[NodeKind]string{KindModule: "mod:", KindPackage: "pkg:", KindFile: "file:", KindSymbol: "sym:", KindTest: "test:"}
	for i, n := range b.Nodes {
		p, ok := prefixes[n.Kind]
		if seenIDs[n.ID] || !validUTF8(n.ID, n.Name, n.Path, n.Signature, n.Doc, n.Error, n.Owner) || !ok || !hasPatternPrefix(n.ID, p) || (n.Lang != "go" && n.Lang != "typescript") || n.Name == "" || !slices.Contains([]string{"scip", "syntax", "lsp", "coverage"}, n.Source) {
			return fmt.Errorf("invalid_node: node[%d] %q (%s)", i, n.ID, n.Kind)
		}
		seenIDs[n.ID] = true
		if n.Path != "" && (strings.ContainsRune(n.Path, '\\') || strings.IndexByte(n.Path, 0) >= 0 || slices.ContainsFunc(strings.Split(n.Path, "/"), func(s string) bool { return s == "" || s == "." || s == ".." })) {
			return fmt.Errorf("invalid_node: node[%d] invalid relative path %q", i, n.Path)
		}
		if r := n.Range; r != nil && (r.StartLine < 1 || r.StartLine > maxJSONInt || r.EndLine < 1 || r.EndLine > maxJSONInt || r.StartCol < 0 || r.StartCol > maxJSONInt || r.EndCol < 0 || r.EndCol > maxJSONInt) {
			return fmt.Errorf("invalid_node: node[%d] range out of bounds: %+v", i, *r)
		}
		if (n.SymbolKind != "" && (n.Kind != KindSymbol || !slices.Contains([]string{"function", "method", "type", "interface", "field", "const", "var", "class", "enum"}, n.SymbolKind))) || (n.ContentSHA256 != "" && (n.Kind != KindFile || len(n.ContentSHA256) != 64 || strings.IndexFunc(n.ContentSHA256, func(r rune) bool { return (r < '0' || r > '9') && (r < 'a' || r > 'f') }) >= 0)) || (n.Error != "" && n.Kind != KindFile) {
			return fmt.Errorf("invalid_node: node[%d] %q invalid symbol/sha/error", i, n.ID)
		}
		if isC := n.Kind == KindModule || n.Kind == KindPackage; (isC && n.Owner != "") || (!isC && !hasPatternPrefix(n.Owner, "file:")) {
			return fmt.Errorf("invalid_node: node[%d] invalid owner %q", i, n.Owner)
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

func hasPatternPrefix(s, p string) bool {
	return strings.HasPrefix(s, p) && len(s) > len(p) && s[len(p)] != '\n'
}

func validUTF8(ss ...string) bool {
	return !slices.ContainsFunc(ss, func(s string) bool { return !utf8.ValidString(s) })
}

func nonblank(r rune) bool { return !unicode.IsSpace(r) && (r < 0x1c || r > 0x1f) }
