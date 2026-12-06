package git

import (
	"fmt"
	"sync"

	"github.com/lookmanrays/purser/internal/kernel/codec"
)

// Prepared holds the intent digest, bound repository instance, and changed paths
// produced before authorization.
type Prepared struct {
	IntentDigest       string
	RepositoryInstance string
	ChangedPaths       []string
}

// AuthorizeFunc is the launcher's cutoff (gate.AuthorizeAttempt): the receipt as
// its JSON object, and whether this call committed a fresh release. It runs
// with the lease held and must not call back into the broker.
type AuthorizeFunc func(p Prepared) (receipt map[string]any, release bool, err error)

// Hooks interrupt Dispatch at its named boundaries; tests only.
type Hooks struct {
	AfterAuthorization func()
	AfterWrite         func()
}

// Broker serializes releases under an exclusive repository lease.
type Broker struct {
	binding    Binding
	dispatchMu sync.Mutex
	mu         sync.Mutex
	lease      *Lease
}

// OpenBroker acquires the exclusive repository lease.
func OpenBroker(b Binding) (*Broker, error) {
	lease, err := Open(b, true)
	if err != nil {
		return nil, err
	}
	return &Broker{binding: b, lease: lease}, nil
}

// Prepare checks the current repository and derives the facts for authorization.
func (br *Broker) Prepare(value map[string]any) (Prepared, error) {
	br.mu.Lock()
	defer br.mu.Unlock()
	if br.lease == nil {
		return Prepared{}, gitError("broker_lease_ended", br.binding.Resource, nil)
	}
	intent, err := parseIntent(value)
	if err != nil {
		return Prepared{}, err
	}
	return br.prepareLocked(intent)
}

func (br *Broker) prepareLocked(intent gitIntent) (Prepared, error) {
	if br.lease == nil {
		return Prepared{}, gitError("broker_lease_ended", br.binding.Resource, nil)
	}
	if err := intent.checkScope(br.binding); err != nil {
		return Prepared{}, err
	}
	report := newReport(br.binding, intent, "")
	if err := inspect(br.lease, br.binding, &report); err != nil {
		return Prepared{}, err
	}
	paths, err := br.lease.ChangedPaths(intent.old.oid, intent.target.oid)
	if err != nil {
		return Prepared{}, err
	}
	return Prepared{IntentDigest: intent.digest, RepositoryInstance: br.binding.RepositoryInstance, ChangedPaths: paths}, nil
}

// Dispatch obtains a fresh cutoff and publishes the branch and receipt together.
func (br *Broker) Dispatch(value map[string]any, attempt string, authorize AuthorizeFunc, hooks Hooks) (map[string]any, bool, error) {
	if !codec.ValidID(attempt) {
		return nil, false, gitError("invalid_attempt", "attempt must be a record ID", nil)
	}
	intent, err := parseIntent(value)
	if err != nil {
		return nil, false, err
	}
	br.dispatchMu.Lock()
	defer br.dispatchMu.Unlock()

	receipt, release, err := br.cutoff(intent, attempt, authorize)
	if err != nil {
		return nil, false, err
	}
	if !release {
		return receipt, false, nil
	}
	details, _ := receipt["details"].(map[string]any)
	if receipt["disposition"] != "admitted" || len(details) != 4 ||
		details["effect"] != intent.effect || details["attempt"] != attempt ||
		details["intent_digest"] != intent.digest || details["state"] != "dispatching" {
		return nil, false, gitError("authorization_mismatch", attempt, nil)
	}
	if hooks.AfterAuthorization != nil {
		hooks.AfterAuthorization()
	}
	if err := br.publish(intent, attempt); err != nil {
		return nil, false, err
	}
	if hooks.AfterWrite != nil {
		hooks.AfterWrite()
	}
	return receipt, true, nil
}

func (br *Broker) cutoff(intent gitIntent, attempt string, authorize AuthorizeFunc) (map[string]any, bool, error) {
	br.mu.Lock()
	defer br.mu.Unlock()
	facts, err := br.prepareLocked(intent)
	if err != nil {
		return nil, false, err
	}
	if authorize == nil {
		return nil, false, gitError("authorization_mismatch", "missing cutoff callback", nil)
	}
	receipt, release, err := authorize(facts)
	if err != nil {
		return nil, false, fmt.Errorf("authorize Git attempt %s: %w", attempt, err)
	}
	return receipt, release, nil
}

func (br *Broker) publish(intent gitIntent, attempt string) error {
	br.mu.Lock()
	defer br.mu.Unlock()
	if br.lease == nil {
		return gitError("broker_lease_ended", br.binding.Resource, nil)
	}
	commands := fmt.Sprintf("start\nupdate %s %s %s\ncreate %s %s\nprepare\ncommit\n",
		intent.resource, intent.target.oid, intent.old.oid, receiptPrefix+intent.digest, intent.target.oid)
	_, err := br.lease.output([]byte(commands), "update-ref", "--no-deref", "--stdin", "--create-reflog",
		"-m", "purser.effect "+intent.digest+" "+attempt)
	return err
}

// Close ends the broker's lease. An inherited descriptor keeps any native
// writer fenced until that writer exits.
func (br *Broker) Close() error {
	br.mu.Lock()
	defer br.mu.Unlock()
	if br.lease == nil {
		return nil
	}
	err := br.lease.Close()
	br.lease = nil
	return err
}
