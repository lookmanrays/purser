package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite" // Register sqlite database/sql driver.
)

const danglingPred = `NOT EXISTS (SELECT 1 FROM nodes n WHERE n.id = edges.from_id) OR NOT EXISTS (SELECT 1 FROM nodes n WHERE n.id = edges.to_id)`

// Store holds the derived graph index.
type Store struct{ db *sql.DB }

func unavail(op string, err error) error { return fmt.Errorf("unavailable: %s: %w", op, err) }

// Open opens the graph store at the given path.
func Open(path string) (*Store, error) {
	if path == "" {
		path = ".purser/graph.db"
	}
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, unavail("create store dir", err)
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, unavail("open sqlite", err)
	}
	db.SetMaxOpenConns(1)
	pragmas := "PRAGMA busy_timeout=5000; PRAGMA foreign_keys=OFF;"
	if path != ":memory:" {
		pragmas = "PRAGMA journal_mode=WAL; " + pragmas
	}
	const schema = `CREATE TABLE IF NOT EXISTS nodes (id TEXT PRIMARY KEY, kind TEXT NOT NULL, lang TEXT NOT NULL, name TEXT NOT NULL, path TEXT NOT NULL DEFAULT '', exported INTEGER NOT NULL DEFAULT 0, owner TEXT NOT NULL DEFAULT '', raw BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS idx_nodes_name ON nodes(name); CREATE INDEX IF NOT EXISTS idx_nodes_path ON nodes(path); CREATE INDEX IF NOT EXISTS idx_nodes_owner ON nodes(owner);
CREATE TABLE IF NOT EXISTS edges (from_id TEXT NOT NULL, to_id TEXT NOT NULL, kind TEXT NOT NULL, source TEXT NOT NULL, weight INTEGER NOT NULL, PRIMARY KEY (from_id, kind, to_id));
CREATE INDEX IF NOT EXISTS idx_edges_from_kind ON edges(from_id, kind); CREATE INDEX IF NOT EXISTS idx_edges_to_kind ON edges(to_id, kind);
CREATE TABLE IF NOT EXISTS meta (id INTEGER PRIMARY KEY CHECK (id = 1), raw BLOB NOT NULL);`
	if _, err := db.Exec(pragmas + schema); err != nil {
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

// Close closes the graph store.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Replace atomically replaces the batch's file-owned content and writes metadata.
func (s *Store) Replace(b Batch, m Meta) error {
	db, err := s.openDB()
	if err != nil {
		return err
	}
	if err := validateBatch(b); err != nil {
		return err
	}
	m.UpdatedAt = m.UpdatedAt.UTC()
	metaRaw, err := json.Marshal(m)
	if err != nil {
		return unavail("marshal meta", err)
	}
	tx, err := db.Begin()
	if err != nil {
		return unavail("begin replace", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := deleteOwned(tx, b.Files); err != nil {
		return unavail("delete owned rows", err)
	}
	if err := execPrepared(tx, `INSERT INTO nodes (id, kind, lang, name, path, exported, owner, raw) VALUES (?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET kind=excluded.kind, lang=excluded.lang, name=excluded.name, path=excluded.path, exported=excluded.exported, owner=excluded.owner, raw=excluded.raw`,
		len(b.Nodes), func(i int) ([]any, error) {
			n := b.Nodes[i]
			raw, err := json.Marshal(n)
			exp := 0
			if n.Exported {
				exp = 1
			}
			return []any{n.ID, string(n.Kind), n.Lang, n.Name, n.Path, exp, n.Owner, raw}, err
		}); err != nil {
		return unavail("insert nodes", err)
	}
	if err := execPrepared(tx, `INSERT INTO edges (from_id, to_id, kind, source, weight) VALUES (?,?,?,?,?) ON CONFLICT(from_id, kind, to_id) DO UPDATE SET source=excluded.source, weight=excluded.weight`,
		len(b.Edges), func(i int) ([]any, error) {
			e := b.Edges[i]
			return []any{e.From, e.To, string(e.Kind), e.Source, e.Weight}, nil
		}); err != nil {
		return unavail("insert edges", err)
	}
	if _, err := tx.Exec(`INSERT INTO meta (id, raw) VALUES (1, ?) ON CONFLICT(id) DO UPDATE SET raw=excluded.raw`, metaRaw); err != nil {
		return unavail("write metadata", err)
	}
	return tx.Commit()
}

func deleteOwned(tx *sql.Tx, files []string) error {
	for start := 0; start < len(files); start += 500 {
		chunk := files[start:min(start+500, len(files))]
		ph, args := strings.Repeat(",?", len(chunk))[1:], make([]any, len(chunk))
		for i, f := range chunk {
			args[i] = f
		}
		if _, err := tx.Exec(`DELETE FROM edges WHERE from_id IN (SELECT id FROM nodes WHERE owner != '' AND owner IN (`+ph+`))`, args...); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM nodes WHERE owner != '' AND owner IN (`+ph+`)`, args...); err != nil {
			return err
		}
	}
	return nil
}

func execPrepared(tx *sql.Tx, sqlStr string, n int, bind func(int) ([]any, error)) error {
	if n == 0 {
		return nil
	}
	stmt, err := tx.Prepare(sqlStr)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()
	for i := range n {
		if args, err := bind(i); err != nil {
			return err
		} else if _, err := stmt.Exec(args...); err != nil {
			return err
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
	if err != nil {
		return 0, unavail("drop dangling edges", err)
	}
	n, err := res.RowsAffected()
	return int(n), err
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
	db, err := s.openDB()
	if err != nil {
		return Stats{}, err
	}
	st := Stats{Nodes: make(map[NodeKind]int), Edges: make(map[EdgeKind]int)}
	if err := forEachRow(db, `SELECT 'n', kind, COUNT(*) FROM nodes GROUP BY kind UNION ALL SELECT 'e', kind, COUNT(*) FROM edges GROUP BY kind`, nil, func(r *sql.Rows) error {
		var tag, k string
		var n int
		err := r.Scan(&tag, &k, &n)
		if tag == "n" {
			st.Nodes[NodeKind(k)] = n
		} else {
			st.Edges[EdgeKind(k)] = n
		}
		return err
	}); err != nil {
		return Stats{}, err
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM edges WHERE ` + danglingPred).Scan(&st.Dangling); err != nil {
		return Stats{}, unavail("count dangling edges", err)
	}
	return st, nil
}

// Digest returns the SHA-256 of the canonical node and edge row stream.
func (s *Store) Digest() (string, error) {
	db, err := s.openDB()
	if err != nil {
		return "", err
	}
	tx, err := db.Begin()
	if err != nil {
		return "", unavail("begin digest", err)
	}
	defer func() { _ = tx.Rollback() }()
	h := sha256.New()
	if err := forEachRow(tx, `SELECT raw FROM nodes ORDER BY id COLLATE BINARY ASC`, nil, func(r *sql.Rows) error {
		var raw []byte
		if err := r.Scan(&raw); err != nil {
			return err
		}
		_, err := h.Write(append(raw, '\n'))
		return err
	}); err != nil {
		return "", err
	}
	if err := forEachRow(tx, `SELECT from_id, to_id, kind, source, weight FROM edges ORDER BY from_id COLLATE BINARY ASC, kind COLLATE BINARY ASC, to_id COLLATE BINARY ASC`, nil, func(r *sql.Rows) error {
		e, err := scanEdge(r)
		if err != nil {
			return err
		}
		wire, err := json.Marshal(e)
		if err == nil {
			_, err = h.Write(append(wire, '\n'))
		}
		return err
	}); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func queryJSONRow[T any](s *Store, query string, args ...any) (T, bool, error) {
	var out T
	db, err := s.openDB()
	if err != nil {
		return out, false, err
	}
	var raw []byte
	if err := db.QueryRow(query, args...).Scan(&raw); errors.Is(err, sql.ErrNoRows) {
		return out, false, nil
	} else if err != nil {
		return out, false, unavail("query row", err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, false, unavail("decode row", err)
	}
	return out, true, nil
}

func forEachRow(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, sqlStr string, args []any, fn func(*sql.Rows) error) error {
	rows, err := q.Query(sqlStr, args...)
	if err != nil {
		return unavail("query rows", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return unavail("process row", err)
		}
	}
	return rows.Err()
}
