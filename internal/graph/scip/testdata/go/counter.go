package counter

// Reader reads the count.
type Reader interface {
	// Value returns the count.
	Value() int
}

// Counter stores a count.
type Counter struct {
	// Count is the current count.
	Count int
}

// Value returns the count.
func (c Counter) Value() int { return c.Count }

// Pair returns two copies of value.
func Pair[T any](value T) (T, T) { return value, value }
