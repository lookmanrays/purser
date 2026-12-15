package counter

import "testing"

// TestPair checks two calls to Pair.
func TestPair(t *testing.T) {
	left, _ := Pair(1)
	right, _ := Pair(1)
	if left != right {
		t.Fatal("pair values differ")
	}
}
