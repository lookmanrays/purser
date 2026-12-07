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
	return queryJSONRow[Node](s, `SELECT raw FROM nodes WHERE id = ?`, id)
}

// Find returns nodes matching the query.
func (s *Store) Find(q Query) ([]Node, error) {
	conds, args := []string(nil), []any(nil)
	for _, f := range [3][2]string{{"name", q.Name}, {"kind", string(q.Kind)}, {"lang", q.Lang}} {
		if f[1] != "" {
			conds, args = append(conds, f[0]+" = ?"), append(args, f[1])
		}
	}
	for _, f := range [2][2]string{{"name", q.NamePrefix}, {"path", q.PathPrefix}} {
		if f[1] != "" {
			conds, args = append(conds, f[0]+" >= ?"), append(args, f[1])
			for b, i := []byte(f[1]), len(f[1])-1; i >= 0; i-- {
				if b[i]++; b[i] != 0 {
					conds, args = append(conds, f[0]+" < ?"), append(args, string(b[:i+1]))
					break
				}
			}
		}
	}
	sqlStr := "SELECT raw FROM nodes"
	if len(conds) > 0 {
		sqlStr += " WHERE " + strings.Join(conds, " AND ")
	}
	if sqlStr += " ORDER BY id COLLATE BINARY ASC"; q.Limit > 0 {
		sqlStr, args = sqlStr+" LIMIT ?", append(args, q.Limit)
	}
	return s.queryNodes(sqlStr, args...)
}

func (s *Store) queryNodes(query string, args ...any) ([]Node, error) {
	var out []Node
	return out, forEachRow(s, query, args, func(r *sql.Rows) error {
		var raw []byte
		var n Node
		err := r.Scan(&raw)
		if err == nil {
			err = json.Unmarshal(raw, &n)
			out = append(out, n)
		}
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

func compareEdge(a, b Edge) int {
	return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.To, b.To))
}

// Edges returns the selected incoming or outgoing edges of a node.
func (s *Store) Edges(id string, d Direction, kinds ...EdgeKind) ([]Edge, error) {
	pred, ok := map[Direction]string{Out: `from_id = ?`, In: `to_id = ?`, Both: `(from_id = ? OR to_id = ?)`}[d]
	if !ok {
		return nil, fmt.Errorf("invalid_direction: %d", d)
	}
	kc, ka := edgeKindFilter("", kinds)
	args := append([]any{id}, ka...)
	if d == Both {
		args = append([]any{id}, args...)
	}
	order := ""
	if d == Out {
		order = ` ORDER BY from_id COLLATE BINARY ASC, kind COLLATE BINARY ASC, to_id COLLATE BINARY ASC`
	}
	var out []Edge
	if err := forEachRow(s, `SELECT from_id, to_id, kind, source, weight FROM edges WHERE `+pred+kc+order, args, func(r *sql.Rows) error {
		e, err := scanEdge(r)
		out = append(out, e)
		return err
	}); err != nil {
		return nil, err
	}
	if d != Out {
		slices.SortFunc(out, compareEdge)
	}
	return out, nil
}

// Neighbors returns a bounded breadth-first neighborhood.
func (s *Store) Neighbors(id string, kinds []EdgeKind, depth, limit int) (Subgraph, error) {
	var sub Subgraph
	return sub, s.withTx(func(tx *sql.Tx) error {
		start, ok, err := queryJSONRow[Node](tx, `SELECT raw FROM nodes WHERE id = ?`, id)
		if err != nil || !ok {
			return cmp.Or(err, fmt.Errorf("not_found: node %q", id))
		}
		if limit <= 0 {
			sub.Truncated = true
			return nil
		}
		sub.Nodes = []Node{start}
		visited, queue, seen := map[string]bool{id: true}, []string{id}, make(map[Edge]struct{})
		kc, ka := edgeKindFilter("e.", kinds)
		q := `SELECT e.from_id, e.to_id, e.kind, e.source, e.weight, n.raw FROM edges e LEFT JOIN nodes n ON n.id = e.to_id WHERE e.from_id = ?` + kc + ` UNION ALL SELECT e.from_id, e.to_id, e.kind, e.source, e.weight, n.raw FROM edges e LEFT JOIN nodes n ON n.id = e.from_id WHERE e.to_id = ?` + kc + ` ORDER BY 3 COLLATE BINARY ASC, 1 COLLATE BINARY ASC, 2 COLLATE BINARY ASC`
		for d := 0; d < depth && len(queue) > 0 && !sub.Truncated; d++ {
			var next []string
			for i := 0; i < len(queue) && !sub.Truncated; i++ {
				u := queue[i]
				args := append(append([]any{u}, ka...), append([]any{u}, ka...)...)
				if err := forEachRow(tx, q, args, func(r *sql.Rows) error {
					var e Edge
					var raw []byte
					if err := r.Scan(&e.From, &e.To, &e.Kind, &e.Source, &e.Weight, &raw); err != nil || len(raw) == 0 {
						return err
					}
					v := e.To
					if v == u {
						v = e.From
					}
					if seen[e] = struct{}{}; visited[v] {
						return nil
					}
					if len(sub.Nodes) >= limit {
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
			queue = next
		}
		for e := range seen {
			if visited[e.From] && visited[e.To] {
				sub.Edges = append(sub.Edges, e)
			}
		}
		slices.SortFunc(sub.Edges, compareEdge)
		return nil
	})
}

// Interface returns a package's exported signatures.
func (s *Store) Interface(pkgID string) ([]Node, error) {
	return s.queryNodes(`WITH c(id) AS MATERIALIZED (SELECT to_id FROM edges WHERE from_id = ? AND kind = 'contains'), ids(id) AS MATERIALIZED (SELECT d.to_id FROM c CROSS JOIN edges d ON d.from_id = c.id WHERE d.kind = 'defines' UNION SELECT s.id FROM c CROSS JOIN nodes s ON s.owner = c.id WHERE s.kind = 'symbol' AND s.exported = 1 AND s.has_sig = 1 UNION SELECT id FROM c) SELECT s.raw FROM ids CROSS JOIN nodes s ON s.id = ids.id WHERE s.kind = 'symbol' AND s.exported = 1 AND s.has_sig = 1 ORDER BY s.name COLLATE BINARY ASC, s.id COLLATE BINARY ASC`, pkgID)
}
