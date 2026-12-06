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
	return e, r.Scan(&e.From, &e.To, &e.Kind, &e.Source, &e.Weight)
}

// Node looks up a node by ID.
func (s *Store) Node(id string) (Node, bool, error) {
	db, err := s.openDB()
	if err != nil {
		return Node{}, false, err
	}
	return queryJSONRow[Node](db, `SELECT raw FROM nodes WHERE id = ?`, id)
}

// Find returns nodes matching the query.
func (s *Store) Find(q Query) ([]Node, error) {
	db, err := s.openDB()
	if err != nil {
		return nil, err
	}
	var conds []string
	var args []any
	for _, f := range [3][2]string{{"name", q.Name}, {"kind", string(q.Kind)}, {"lang", q.Lang}} {
		if f[1] != "" {
			conds, args = append(conds, f[0]+" = ?"), append(args, f[1])
		}
	}
	for _, f := range [2][2]string{{"name", q.NamePrefix}, {"path", q.PathPrefix}} {
		if f[1] == "" {
			continue
		}
		b, i := []byte(f[1]), len(f[1])-1
		for i >= 0 && b[i] == 0xff {
			i--
		}
		if i >= 0 {
			b[i]++
			conds, args = append(conds, f[0]+" >= ? AND "+f[0]+" < ?"), append(args, f[1], string(b[:i+1]))
		} else {
			conds, args = append(conds, f[0]+" >= ?"), append(args, f[1])
		}
	}
	sqlStr := "SELECT raw FROM nodes"
	if len(conds) > 0 {
		sqlStr += " WHERE " + strings.Join(conds, " AND ")
	}
	if sqlStr += " ORDER BY id COLLATE BINARY ASC"; q.Limit > 0 {
		sqlStr, args = sqlStr+" LIMIT ?", append(args, q.Limit)
	}
	return queryNodes(db, sqlStr, args...)
}

func queryNodes(db *sql.DB, query string, args ...any) ([]Node, error) {
	var out []Node
	return out, forEachRow(db, query, args, func(r *sql.Rows) error {
		var raw []byte
		if err := r.Scan(&raw); err != nil {
			return err
		}
		var n Node
		err := json.Unmarshal(raw, &n)
		out = append(out, n)
		return err
	})
}

func edgeKindFilter(prefix string, kinds []EdgeKind) (string, []any) {
	if len(kinds) == 0 {
		return "", nil
	}
	args := make([]any, len(kinds))
	for i, k := range kinds {
		args[i] = string(k)
	}
	return " AND " + prefix + "kind IN (" + strings.Repeat(",?", len(kinds))[1:] + ")", args
}

// Edges returns the selected incoming or outgoing edges of a node.
func (s *Store) Edges(id string, d Direction, kinds ...EdgeKind) ([]Edge, error) {
	db, err := s.openDB()
	if err != nil {
		return nil, err
	}
	pred, ok := map[Direction]string{Out: `from_id = ?`, In: `to_id = ?`, Both: `(from_id = ? OR to_id = ?)`}[d]
	if !ok {
		return nil, fmt.Errorf("invalid_direction: %d", d)
	}
	args := []any{id}
	if d == Both {
		args = append(args, id)
	}
	kc, ka := edgeKindFilter("", kinds)
	var out []Edge
	return out, forEachRow(db, `SELECT from_id, to_id, kind, source, weight FROM edges WHERE `+pred+kc+` ORDER BY from_id COLLATE BINARY ASC, kind COLLATE BINARY ASC, to_id COLLATE BINARY ASC`, append(args, ka...), func(r *sql.Rows) error {
		e, err := scanEdge(r)
		out = append(out, e)
		return err
	})
}

// Neighbors returns a bounded breadth-first neighborhood.
func (s *Store) Neighbors(id string, kinds []EdgeKind, depth, limit int) (Subgraph, error) {
	var sub Subgraph
	err := s.withTx(func(tx *sql.Tx) error {
		start, ok, err := queryJSONRow[Node](tx, `SELECT raw FROM nodes WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("not_found: node %q", id)
		}
		sub.Nodes = []Node{start}
		visited, queue, seen := map[string]bool{id: true}, []string{id}, make(map[Edge]struct{})
		kc, ka := edgeKindFilter("e.", kinds)
		dirs := [2][2]string{{"from_id", "to_id"}, {"to_id", "from_id"}}
		for d := 0; d < depth && len(queue) > 0 && !sub.Truncated; d++ {
			var next []string
			for i := 0; i < len(queue) && !sub.Truncated; i++ {
				u := queue[i]
				for j := 0; j < 2 && !sub.Truncated; j++ {
					q := `SELECT e.from_id, e.to_id, e.kind, e.source, e.weight, n.raw FROM edges e LEFT JOIN nodes n ON n.id = e.` + dirs[j][1] + ` WHERE e.` + dirs[j][0] + ` = ?` + kc
					if err := forEachRow(tx, q, append([]any{u}, ka...), func(r *sql.Rows) error {
						var e Edge
						var raw []byte
						if err := r.Scan(&e.From, &e.To, &e.Kind, &e.Source, &e.Weight, &raw); err != nil {
							return err
						}
						v := e.To
						if v == u {
							v = e.From
						}
						if len(raw) == 0 {
							return nil
						}
						if seen[e] = struct{}{}; visited[v] {
							return nil
						}
						if limit > 0 && len(sub.Nodes) >= limit {
							sub.Truncated = true
							return errStop
						}
						var vn Node
						err := json.Unmarshal(raw, &vn)
						visited[v], sub.Nodes, next = true, append(sub.Nodes, vn), append(next, v)
						return err
					}); err != nil {
						return err
					}
				}
			}
			queue = next
		}
		for e := range seen {
			if visited[e.From] && visited[e.To] {
				sub.Edges = append(sub.Edges, e)
			}
		}
		slices.SortFunc(sub.Edges, func(a, b Edge) int {
			return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.To, b.To))
		})
		return nil
	})
	return sub, err
}

// Interface returns a package's exported signatures.
func (s *Store) Interface(pkgID string) ([]Node, error) {
	db, err := s.openDB()
	if err != nil {
		return nil, err
	}
	const q = `SELECT s.raw FROM nodes s WHERE s.kind = 'symbol' AND s.exported = 1 AND (EXISTS (SELECT 1 FROM edges c JOIN edges d ON d.from_id = c.to_id WHERE c.from_id = ? AND c.kind = 'contains' AND d.to_id = s.id AND d.kind = 'defines') OR EXISTS (SELECT 1 FROM edges c WHERE c.from_id = ? AND c.kind = 'contains' AND (c.to_id = s.owner OR c.to_id = s.id))) ORDER BY s.name COLLATE BINARY ASC, s.id COLLATE BINARY ASC`
	return queryNodes(db, q, pkgID, pkgID)
}
