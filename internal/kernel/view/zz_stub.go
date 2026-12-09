package view

import "time"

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
