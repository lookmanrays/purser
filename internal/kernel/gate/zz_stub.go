package gate

import "github.com/lookmanrays/purser/internal/kernel/store"

var unimplemented = func() { panic("unimplemented: P1-04a") }

// Witness is what the observer measured (reference binding["witness"]).
type Witness struct {
	Candidate   map[string]any // typed candidate identity; see ValidCandidate
	Definition  []byte
	Environment []byte
	Artifact    []byte
}

// Criterion is a verifier's pinned enrollment (reference binding["criterion"]).
type Criterion struct {
	Work        string
	Observer    string
	Definition  []byte
	Environment []byte
}

// MaxProofBytes bounds each byte field of a Witness, Criterion or Premise.
const MaxProofBytes = 8 * 1024 * 1024

// ValidCandidate reports whether v is exactly {kind, algorithm, digest} with
// kind git.commit and algorithm sha1 (40 lowercase hex) or sha256 (64), or kind
// artifact.bytes and algorithm sha256 (64).
func ValidCandidate(_ any) bool { unimplemented(); return false }

// PriorAccess is implemented by operators whose receipts a binding may
// redeliver only if it could act on the op as of the receipt's revision.
type PriorAccess interface {
	PriorAccess(at store.Snapshot, op map[string]any, b Binding) bool
}
