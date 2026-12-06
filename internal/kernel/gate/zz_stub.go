package gate

import "github.com/lookmanrays/purser/internal/kernel/projection"

var unimplemented = func() { panic("unimplemented: P1-08g") }

// GitPreparation is what the trusted launcher measured before Git runs
// (reference binding["git_preparation"], effects-v1.md). P1-08g.
type GitPreparation struct {
	IntentDigest       string   // 64 lowercase hex
	RepositoryInstance string   // 64 lowercase hex
	ChangedPaths       []string // ValidGitPaths; may be empty
}

// GitObservation is the independent observer's report on one attempt
// (reference binding["git_observation"]). P1-08g.
type GitObservation struct {
	IntentDigest        string
	RepositoryInstance  string
	Attempt             string
	State               string // confirmed_happened, confirmed_absent or pending
	Reason              string
	Repository          string
	Resource            string
	ExpectedOld         string
	Target              string
	BranchTip           *string
	ReceiptRef          string
	ReceiptTarget       *string
	WriterQuiescent     bool
	HistoryIntact       bool
	MatchingTransitions *int64
}

// Object is the report as the reference keeps it: exactly the 15 snake_case
// keys of effectpolicy.OBSERVATION, nil as null. effect.reconcile stores
// codec.Encode(Object()).
func (GitObservation) Object() map[string]any { unimplemented(); return nil }

// ValidBranch is effectpolicy.branch: an exact canonical refs/heads/ ref. P1-08g.
func ValidBranch(_ string) bool { unimplemented(); return false }

// ValidGitPaths is effectpolicy.git_paths: sorted, unique, repository-relative
// paths with no NUL and no empty, "." or ".." segment. P1-08g.
func ValidGitPaths(_ []string) bool { unimplemented(); return false }

// Hold asks the gate to hold a sole-op proposal for the principal, as it
// holds commitment.request_acceptance (reference Admission.hold). P1-08g.
type Hold struct {
	ExpiresAt string
	Reads     []string
}

// Approver is implemented by an operator whose held op takes effect when the
// principal approves it (reference Admission.resolve, grant.request). P1-08g.
type Approver interface {
	Approve(t Tentative, request map[string]any) (Outcome, error)
}

// Redelivery reads the receipt an exact retry would get, without appending
// (reference gate.redelivery). P1-08g.
func (*Gate) Redelivery(_ Binding, _ []byte) (projection.Receipt, bool, error) {
	unimplemented()
	return projection.Receipt{}, false, nil
}

// AuthorizeAttempt admits a sole effect.authorize proposal; release is true only
// for the call that committed it (reference gate.authorize_attempt). P1-08g.
func (*Gate) AuthorizeAttempt(_ Binding, _ []byte) (projection.Receipt, bool, error) {
	unimplemented()
	return projection.Receipt{}, false, nil
}
