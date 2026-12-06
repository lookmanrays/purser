package store

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

func scanEdge(r *sql.Rows) (Edge, error) {
	var e Edge
	var kind string
	err := r.Scan(&e.From, &e.To, &kind, &e.Source, &e.Weight)
	e.Kind = EdgeKind(kind)
	return e, err
}

// Node looks up a node by ID.
func (s *Store) Node(id string) (Node, bool, error) {
	return queryJSONRow[Node](s, `SELECT raw FROM nodes WHERE id = ?`, id)
}

// Find returns nodes matching the query.
func (s *Store) Find(q Query) ([]Node, error) {
	db, err := s.openDB()
	if err != nil {
		return nil, err
	}
	var conds []string
	var args []any
	for _, f := range []struct {
		col, val string
		prefix   bool
	}{{"name", q.Name, false}, {"kind", string(q.Kind), false}, {"lang", q.Lang, false}, {"name", q.NamePrefix, true}, {"path", q.PathPrefix, true}} {
		if f.val == "" {
			continue
		}
		if !f.prefix {
			conds, args = append(conds, f.col+" = ?"), append(args, f.val)
		} else if u, ok := prefixUpperBound(f.val); ok {
			conds, args = append(conds, f.col+" >= ? AND "+f.col+" < ?"), append(args, f.val, u)
		} else {
			conds, args = append(conds, f.col+" >= ?"), append(args, f.val)
		}
	}
	sqlStr := "SELECT raw FROM nodes"
	if len(conds) > 0 {
		sqlStr += " WHERE " + strings.Join(conds, " AND ")
	}
	sqlStr += " ORDER BY id COLLATE BINARY ASC"
	if q.Limit > 0 {
		sqlStr, args = sqlStr+" LIMIT ?", append(args, q.Limit)
	}
	return queryNodes(db, sqlStr, args...)
}

func prefixUpperBound(prefix string) (string, bool) {
	b := []byte(prefix)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] < 0xff {
			b[i]++
			return string(b[:i+1]), true
		}
	}
	return "", false
}

func queryNodes(db *sql.DB, query string, args ...any) ([]Node, error) {
	var out []Node
	err := forEachRow(db, query, args, func(r *sql.Rows) error {
		var raw []byte
		if err := r.Scan(&raw); err != nil {
			return err
		}
		var n Node
		err := json.Unmarshal(raw, &n)
		out = append(out, n)
		return err
	})
	return out, err
}

// Edges returns the selected incoming or outgoing edges of a node.
func (s *Store) Edges(id string, d Direction, kinds ...EdgeKind) ([]Edge, error) {
	db, err := s.openDB()
	if err != nil {
		return nil, err
	}
	var pred string
	var args []any
	switch d {
	case Out:
		pred, args = `from_id = ?`, []any{id}
	case In:
		pred, args = `to_id = ?`, []any{id}
	case Both:
		pred, args = `(from_id = ? OR to_id = ?)`, []any{id, id}
	default:
		return nil, fmt.Errorf("invalid_direction: %d", d)
	}
	if len(kinds) > 0 {
		pred += " AND kind IN (" + strings.Repeat(",?", len(kinds))[1:] + ")"
		for _, k := range kinds {
			args = append(args, string(k))
		}
	}
	var out []Edge
	err = forEachRow(db, `SELECT from_id, to_id, kind, source, weight FROM edges WHERE `+pred+` ORDER BY from_id COLLATE BINARY ASC, kind COLLATE BINARY ASC, to_id COLLATE BINARY ASC`, args, func(r *sql.Rows) error {
		e, err := scanEdge(r)
		out = append(out, e)
		return err
	})
	return out, err
}

// Neighbors returns a bounded breadth-first neighborhood.
func (s *Store) Neighbors(id string, kinds []EdgeKind, depth, limit int) (Subgraph, error) {
	start, ok, err := s.Node(id)
	if err != nil {
		return Subgraph{}, err
	}
	if !ok {
		return Subgraph{}, fmt.Errorf("not_found: node %q", id)
	}
	visited, nodes, queue := map[string]bool{id: true}, []Node{start}, []string{id}
	seenEdges, truncated := make(map[Edge]struct{}), false
	for d := 0; d < depth && len(queue) > 0 && !truncated; d++ {
		var next []string
		for i := 0; i < len(queue) && !truncated; i++ {
			u := queue[i]
			edges, err := s.Edges(u, Both, kinds...)
			if err != nil {
				return Subgraph{}, err
			}
			for _, e := range edges {
				seenEdges[e] = struct{}{}
				v := e.To
				if v == u {
					v = e.From
				}
				if visited[v] {
					continue
				}
				vn, found, err := s.Node(v)
				if err != nil {
					return Subgraph{}, err
				}
				if !found {
					continue
				}
				if limit > 0 && len(nodes) >= limit {
					truncated = true
					break
				}
				visited[v], nodes, next = true, append(nodes, vn), append(next, v)
			}
		}
		queue = next
	}
	var outEdges []Edge
	for e := range seenEdges {
		if visited[e.From] && visited[e.To] {
			outEdges = append(outEdges, e)
		}
	}
	slices.SortFunc(outEdges, func(a, b Edge) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.To, b.To))
	})
	return Subgraph{Nodes: nodes, Edges: outEdges, Truncated: truncated}, nil
}

// Interface returns a package's exported signatures.
func (s *Store) Interface(pkgID string) ([]Node, error) {
	db, err := s.openDB()
	if err != nil {
		return nil, err
	}
	const q = `SELECT s.raw FROM nodes s WHERE s.kind = 'symbol' AND s.exported = 1 AND (
		EXISTS (SELECT 1 FROM edges c JOIN edges d ON d.from_id = c.to_id WHERE c.from_id = ? AND c.kind = 'contains' AND d.to_id = s.id AND d.kind = 'defines')
		OR EXISTS (SELECT 1 FROM edges c WHERE c.from_id = ? AND c.kind = 'contains' AND (c.to_id = s.owner OR c.to_id = s.id))
	) ORDER BY s.name COLLATE BINARY ASC, s.id COLLATE BINARY ASC`
	return queryNodes(db, q, pkgID, pkgID)
}
