package git

var unimplemented = func() { panic("unimplemented: P1-08d") }

// Prepared holds the intent digest, bound repository instance, and changed paths
// produced before authorization.
type Prepared struct {
	IntentDigest       string
	RepositoryInstance string
	ChangedPaths       []string
}

// Report is the fifteen-field observation; JSON keys and nulls exactly as the
// reference report.
type Report struct {
	IntentDigest        string  `json:"intent_digest"`
	RepositoryInstance  string  `json:"repository_instance"`
	Attempt             string  `json:"attempt"`
	State               string  `json:"state"`
	Reason              string  `json:"reason"`
	Repository          string  `json:"repository"`
	Resource            string  `json:"resource"`
	ExpectedOld         string  `json:"expected_old"`
	Target              string  `json:"target"`
	BranchTip           *string `json:"branch_tip"`
	ReceiptRef          string  `json:"receipt_ref"`
	ReceiptTarget       *string `json:"receipt_target"`
	WriterQuiescent     bool    `json:"writer_quiescent"`
	HistoryIntact       bool    `json:"history_intact"`
	MatchingTransitions *int64  `json:"matching_transitions"`
}

// AuthorizeFunc is the launcher's cutoff (gate.AuthorizeAttempt): the receipt as
// its JSON object, and whether this call committed a fresh release.
type AuthorizeFunc func(p Prepared) (receipt map[string]any, release bool, err error)

// Hooks interrupt Dispatch at its named boundaries; tests only.
type Hooks struct {
	AfterAuthorization func()
	AfterWrite         func()
}

// Broker serializes preparation and atomic Git dispatch under an exclusive lease.
type Broker struct{}

// OpenBroker acquires an exclusive repository lease and returns a Broker.
func OpenBroker(_ Binding) (*Broker, error) {
	unimplemented()
	return nil, nil
}

// Prepare validates intent and repository state and returns the preparation facts.
func (*Broker) Prepare(_ map[string]any) (Prepared, error) {
	unimplemented()
	return Prepared{}, nil
}

// Dispatch prepares, invokes the authorization cutoff, and atomically updates the
// branch and protected receipt ref.
func (*Broker) Dispatch(_ map[string]any, _ string, _ AuthorizeFunc, _ Hooks) (map[string]any, bool, error) {
	unimplemented()
	return nil, false, nil
}

// Close closes the broker's underlying lease.
func (*Broker) Close() error {
	unimplemented()
	return nil
}

// Observe inspects the repository under a fresh shared lease without writing.
func Observe(_ Binding, _ map[string]any, _ string) (Report, error) {
	unimplemented()
	return Report{}, nil
}
