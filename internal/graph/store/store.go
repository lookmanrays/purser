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

var errStop = errors.New("stop")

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
	return s.db.Close()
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
		for start := 0; start < len(b.Files); start += 500 {
			chunk := b.Files[start:min(start+500, len(b.Files))]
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
		const insSQL = `INSERT INTO nodes (id, kind, lang, name, path, exported, owner, raw) VALUES (?,?,?,?,?,?,?,?)`
		const upsSQL = insSQL + ` ON CONFLICT(id) DO UPDATE SET kind=excluded.kind, lang=excluded.lang, name=excluded.name, path=excluded.path, exported=excluded.exported, owner=excluded.owner, raw=excluded.raw`
		const edgeSQL = `INSERT INTO edges (from_id, to_id, kind, source, weight) VALUES (?,?,?,?,?) ON CONFLICT(from_id, kind, to_id) DO UPDATE SET source=excluded.source, weight=excluded.weight`
		if err := execBatch(tx, insSQL, len(b.Nodes), func(i int) ([]any, bool, error) { return nodeRowArgs(b.Nodes[i], false) }); err != nil {
			return unavail("insert owned nodes", err)
		}
		if err := execBatch(tx, upsSQL, len(b.Nodes), func(i int) ([]any, bool, error) { return nodeRowArgs(b.Nodes[i], true) }); err != nil {
			return unavail("upsert ownerless nodes", err)
		}
		if err := execBatch(tx, edgeSQL, len(b.Edges), func(i int) ([]any, bool, error) {
			e := b.Edges[i]
			return []any{e.From, e.To, string(e.Kind), e.Source, e.Weight}, true, nil
		}); err != nil {
			return unavail("insert edges", err)
		}
		if _, err := tx.Exec(`INSERT INTO meta (id, raw) VALUES (1, ?) ON CONFLICT(id) DO UPDATE SET raw=excluded.raw`, metaRaw); err != nil {
			return unavail("write metadata", err)
		}
		return tx.Commit()
	})
}

func nodeRowArgs(n Node, ownerless bool) ([]any, bool, error) {
	if (n.Owner == "") != ownerless {
		return nil, false, nil
	}
	raw, err := json.Marshal(n)
	exp := 0
	if n.Exported {
		exp = 1
	}
	return []any{n.ID, string(n.Kind), n.Lang, n.Name, n.Path, exp, n.Owner, raw}, true, err
}

func execBatch(tx *sql.Tx, sqlStr string, n int, bind func(int) ([]any, bool, error)) error {
	var stmt *sql.Stmt
	defer func() {
		if stmt != nil {
			_ = stmt.Close()
		}
	}()
	for i := range n {
		args, ok, err := bind(i)
		if err != nil {
			return err
		}
		if ok {
			if stmt == nil {
				if stmt, err = tx.Prepare(sqlStr); err != nil {
					return err
				}
			}
			if _, err := stmt.Exec(args...); err != nil {
				return err
			}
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
	db, err := s.openDB()
	if err != nil {
		return Meta{}, err
	}
	m, ok, err := queryJSONRow[Meta](db, `SELECT raw FROM meta WHERE id = 1`)
	if err == nil && ok {
		m.UpdatedAt = m.UpdatedAt.UTC()
	}
	return m, err
}

// Stats returns graph entity and dangling edge counts.
func (s *Store) Stats() (Stats, error) {
	st := Stats{Nodes: make(map[NodeKind]int), Edges: make(map[EdgeKind]int)}
	err := s.withTx(func(tx *sql.Tx) error {
		err := forEachRow(tx, `SELECT 'n', kind, COUNT(*) FROM nodes GROUP BY kind UNION ALL SELECT 'e', kind, COUNT(*) FROM edges GROUP BY kind`, nil, func(r *sql.Rows) error {
			var tag, k string
			var n int
			err := r.Scan(&tag, &k, &n)
			if tag == "n" {
				st.Nodes[NodeKind(k)] = n
			} else {
				st.Edges[EdgeKind(k)] = n
			}
			return err
		})
		if err == nil {
			err = tx.QueryRow(`SELECT COUNT(*) FROM edges WHERE ` + danglingPred).Scan(&st.Dangling)
		}
		return err
	})
	return st, err
}

// Digest returns the SHA-256 of the canonical node and edge row stream.
func (s *Store) Digest() (string, error) {
	h := sha256.New()
	write := func(b []byte, err error) error {
		if err == nil {
			_, err = h.Write(append(b, '\n'))
		}
		return err
	}
	err := s.withTx(func(tx *sql.Tx) error {
		if err := forEachRow(tx, `SELECT raw FROM nodes ORDER BY id COLLATE BINARY ASC`, nil, func(r *sql.Rows) error {
			var raw []byte
			return write(raw, r.Scan(&raw))
		}); err != nil {
			return err
		}
		return forEachRow(tx, `SELECT from_id, to_id, kind, source, weight FROM edges ORDER BY from_id COLLATE BINARY ASC, kind COLLATE BINARY ASC, to_id COLLATE BINARY ASC`, nil, func(r *sql.Rows) error {
			e, err := scanEdge(r)
			if err != nil {
				return err
			}
			return write(json.Marshal(e))
		})
	})
	return fmt.Sprintf("%x", h.Sum(nil)), err
}

func queryJSONRow[T any](q interface{ QueryRow(string, ...any) *sql.Row }, query string, args ...any) (T, bool, error) {
	var out T
	var raw []byte
	if err := q.QueryRow(query, args...).Scan(&raw); errors.Is(err, sql.ErrNoRows) {
		return out, false, nil
	} else if err != nil {
		return out, false, unavail("query row", err)
	}
	return out, true, json.Unmarshal(raw, &out)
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
		if err := fn(rows); errors.Is(err, errStop) {
			return nil
		} else if err != nil {
			return unavail("process row", err)
		}
	}
	return rows.Err()
}
