package view

import (
	"time"

	"github.com/lookmanrays/purser/internal/kernel/impact"
	"github.com/lookmanrays/purser/internal/kernel/projection"
)

var unimplemented = func() { panic("unimplemented: P1-05") }

// Reason identifies a reason and the records that explain it.
type Reason struct {
	Code string
	Refs []string
}

// Basis is the canonical outcome basis.
type Basis map[string]any

// View derives work outcomes and closure from a projection.
type View struct{}

// Graph returns the support graph of the projection.
func (*View) Graph() *impact.Graph { unimplemented(); return nil }

// New constructs a view of p.
func New(_ projection.Projection) *View { unimplemented(); return nil }

// Basis returns the canonical outcome basis of the work.
func (*View) Basis(_ string) (Basis, error) { unimplemented(); return nil, nil }

// Outcome returns the digest of the current eligible outcome.
func (*View) Outcome(_ string) (string, error) { unimplemented(); return "", nil }

// Closable reports outcome eligibility and the reasons that block it.
func (*View) Closable(_ string, _ time.Time) (bool, []Reason) { unimplemented(); return false, nil }

// Closed reports whether a recorded closure agrees with the current outcome.
func (*View) Closed(_ string) bool { unimplemented(); return false }

// Reasons explains the current state of a record.
func (*View) Reasons(_ string, _ time.Time) []Reason { unimplemented(); return nil }

// Reads lists the records used to evaluate a work outcome.
func (*View) Reads(_ string) []string { unimplemented(); return nil }

// Artifacts lists the artifact digests used by a work outcome.
func (*View) Artifacts(_ string) []string { unimplemented(); return nil }
