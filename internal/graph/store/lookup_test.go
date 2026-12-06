//go:build !race

package store_test

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/graph/store"
)

func TestAC7_ExactNameLookupUnderFiveMilliseconds(t *testing.T) {
	defer guard(t)
	s := openStore(t, filepath.Join(t.TempDir(), "graph.db"))
	f := loadFixture(t)
	const nodeCount = 200_000

	file := f.node(t, "credit.go")
	symbol := f.node(t, "ApplyCredit")
	b := store.Batch{Files: []string{file.ID}, Nodes: make([]store.Node, nodeCount)}
	b.Nodes[0] = file
	for i := 1; i < len(b.Nodes); i++ {
		n := symbol
		n.Name = fmt.Sprintf("Lookup%06d", i)
		n.ID = strings.Replace(symbol.ID, symbol.Name, n.Name, 1)
		b.Nodes[i] = n
	}
	m := f.Meta
	m.AffectedFiles = 1
	replace(t, s, b, m)

	var latencies [9]time.Duration
	for i := range latencies {
		want := b.Nodes[(i+1)*nodeCount/(len(latencies)+1)]
		start := time.Now()
		got, err := s.Find(store.Query{Name: want.Name})
		latencies[i] = time.Since(start)
		if err != nil || len(got) != 1 || got[0].ID != want.ID {
			t.Fatalf("Find(%q) = %+v, %v, want only %q", want.Name, got, err, want.ID)
		}
	}

	// Use the median of distinct exact-name lookups to tolerate CI scheduling pauses.
	slices.Sort(latencies[:])
	if median := latencies[len(latencies)/2]; median >= 5*time.Millisecond {
		t.Fatalf("median lookup in %d nodes took %s, want <5ms (samples %v)", nodeCount, median, latencies)
	}
}
