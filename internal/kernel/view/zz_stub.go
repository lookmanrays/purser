package view

import (
	"time"

	"github.com/lookmanrays/purser/internal/kernel/projection"
)

var unimplemented = func() { panic("unimplemented: P1-05q") }

// FrontierItem is one q10 row, ordered by action then subject.
type FrontierItem struct {
	Action  string
	Subject string
}

// Capability is an active grant held by the work's current executor.
type Capability struct {
	Grant              string
	Slot               string
	Capability         string
	Repository         string
	RepositoryInstance string
	Resource           string
	Paths              []string
	ExpiresAt          string
}

// Answers returns the q01 through q10 status answers.
func (*View) Answers(_ time.Time) map[string]any { unimplemented(); return nil }

// Frontier returns the typed q10 rows.
func (*View) Frontier(_ time.Time) []FrontierItem { unimplemented(); return nil }

// Capabilities returns the current executor's grants in grant-ID order.
func (*View) Capabilities(_ string, _ time.Time) []Capability { unimplemented(); return nil }

// Unresolved reports whether an attempt is dispatching or pending.
func Unresolved(_ string) bool { unimplemented(); return false }

// GrantState returns revoked, expired or active at the given instant.
func GrantState(_ map[string]any, _ time.Time) string { unimplemented(); return "" }

// LiveAuthority checks the grant against the intent, measured instance and paths.
func (*View) LiveAuthority(_ map[string]any, _ string, _ []string, _ time.Time) string {
	unimplemented()
	return ""
}

// RefAttempts lists attempts on the same ref across commitments.
func (*View) RefAttempts(_ map[string]any) []projection.Record { unimplemented(); return nil }

// Dispatchable returns the refusal code or an empty string for an eligible effect.
func (*View) Dispatchable(_ map[string]any, _ time.Time) string { unimplemented(); return "" }
