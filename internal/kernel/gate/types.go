package gate

import (
	"time"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/projection"
	"github.com/lookmanrays/purser/internal/kernel/store"
)

// Binding comes only from trusted ingress, never from proposal JSON.
type Binding struct {
	ActorID        string
	Role           string // principal, intake, planner, executor, observer, verifier, broker
	PrincipalID    string
	Commitment     *string
	Assignment     *string
	Witness        *Witness        // observer proof for observation.record (P1-04a)
	Criterion      *Criterion      // verifier proof for trusted enrollment in obligation.set (P1-04a)
	Premise        *Premise        // observer proof for assumption.observe (P1-07)
	GitPreparation *GitPreparation // executor or broker proof for effect.request and effect.authorize (P1-08g)
	GitObservation *GitObservation // observer proof for effect.reconcile (P1-08g)
	Attachments    map[string]any  // binding keys ingress did not recognize: any entry is unauthenticated
}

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

// Premise is the evidence an observer measured for an assumption (reference binding["premise"]).
type Premise struct {
	Artifact []byte
}

// MaxProofBytes bounds each byte field of a Witness, Criterion or Premise.
const MaxProofBytes = 8 * 1024 * 1024

// Proposal is the envelope for operations to be admitted.
type Proposal struct {
	V             int64
	ProposalID    string
	Commitment    string
	BaseRevision  int64
	Ops           []any // each entry exactly as decoded; a non-object entry is rejected with invalid_op
	Justification []string
}

// ArtifactStore is the content-addressed byte store operators use to stage witness bytes.
type ArtifactStore interface {
	Put(data []byte) (digest string, err error)
	Get(digest string) ([]byte, error)
	Has(digest string) (bool, error)
}

// Tentative is the state an operator sees: the committed snapshot plus
// the events earlier ops in the same proposal produced.
type Tentative struct {
	Projection projection.Projection
	Revision   int64
	At         time.Time
	Binding    Binding
	Commitment string
	Artifacts  ArtifactStore
	OpCount    int                    // ops in the proposal (P1-08g)
	Base       *projection.Projection // the snapshot at BaseRevision when it is neither 0 nor the head (P1-07)
}

// Rejection describes a semantic refusal with code and details.
type Rejection struct {
	Code    string
	Details map[string]any
}

// Pending describes a held approval outcome.
type Pending struct {
	ApprovalID string
	Events     []codec.EventSpec
}

// Outcome holds the result of an operator application.
type Outcome struct {
	Events    []codec.EventSpec
	Rejection *Rejection
	Pending   *Pending
	Hold      *Hold          // P1-08g
	Details   map[string]any // admitted receipt details from this apply
}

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

// Operator evaluates an admission operation.
//
// Apply checks the op's syntax and authorization before recording any read,
// and records every read before any state-dependent check: the reference's
// validate, read_set and apply phases, in that order. Apply is pure apart
// from artifact writes: the gate calls it once on the committed start for
// validation and reads, and once on the tentative state for its outcome
// (P1-04e). A state check that the reference makes in apply, such as a
// missing record an earlier op creates, records its reads first.
type Operator interface {
	Name() string
	Apply(t Tentative, op map[string]any, reads *ReadSet) (Outcome, error)
}

// Options supplies dependencies for Gate construction.
type Options struct {
	Store     *store.Store
	Artifacts ArtifactStore
	Clock     store.Clock
}
