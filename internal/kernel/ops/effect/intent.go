package effect

import (
	"strings"
	"unicode"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
)

const (
	// Capability is the Git effect capability.
	Capability = "git.commit"
	// Broker is the trusted Git broker actor.
	Broker = "broker:git"
	// Observer is the trusted Git observer actor.
	Observer = "observer:git"
)

// IntentDigest hashes the canonical intent in the effect domain.
func IntentDigest(intent map[string]any) (string, error) {
	return codec.Hash(codec.TagEffect, intent)
}

// ReceiptRef derives the protected receipt ref from the intent digest.
func ReceiptRef(digest string) string { return "refs/purser/receipts/" + digest }

// ValidIntent reports whether v is a valid Git effect intent.
func ValidIntent(v any) bool {
	intent, ok := v.(map[string]any)
	if !ok || len(intent) != 13 {
		return false
	}
	for _, key := range []string{"repository", "commitment", "work", "assignment", "slot", "effect", "grant"} {
		id, _ := intent[key].(string)
		if !codec.ValidID(id) {
			return false
		}
	}
	resource, _ := intent["resource"].(string)
	if !positiveInteger(intent["generation"]) || intent["capability"] != Capability ||
		!gate.ValidBranch(resource) || !nonblank(intent["purpose"]) {
		return false
	}
	old, oldOK := gitCandidate(intent["expected_old"])
	target, targetOK := gitCandidate(intent["target"])
	return oldOK && targetOK && old["algorithm"] == target["algorithm"] && old["digest"] != target["digest"]
}

func gitCandidate(v any) (map[string]any, bool) {
	fields, _ := v.(map[string]any)
	if !gate.ValidCandidate(v) || fields["kind"] != Capability {
		return nil, false
	}
	return fields, strings.Trim(fields["digest"].(string), "0") != ""
}

func positiveInteger(v any) bool {
	switch n := v.(type) {
	case int64:
		return n > 0
	case int:
		return n > 0
	default:
		return false
	}
}

func nonblank(v any) bool {
	s, _ := v.(string)
	// Python str.strip also treats U+001C through U+001F as whitespace.
	return strings.TrimFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || r >= '\x1c' && r <= '\x1f'
	}) != ""
}

// Observes reports whether a gate-validated observation supports the disposition of the attempt.
func Observes(o gate.GitObservation, effect map[string]any, attempt string) bool {
	intent, _ := effect["intent"].(map[string]any)
	digest, ok := effect["intent_digest"].(string)
	old, _ := intent["expected_old"].(map[string]any)
	target, _ := intent["target"].(map[string]any)
	if !ok || o.IntentDigest != digest || o.RepositoryInstance != effect["repository_instance"] ||
		o.Attempt != attempt || o.ReceiptRef != ReceiptRef(digest) ||
		o.Repository != intent["repository"] || o.Resource != intent["resource"] ||
		o.ExpectedOld != old["digest"] || o.Target != target["digest"] {
		return false
	}
	if o.State == "pending" {
		return true
	}
	if !o.WriterQuiescent || !o.HistoryIntact || o.MatchingTransitions == nil {
		return false
	}
	if o.State == "confirmed_absent" {
		return o.Reason == "quiescent_no_application" && *o.MatchingTransitions == 0 &&
			o.ReceiptTarget == nil && o.BranchTip != nil && *o.BranchTip == o.ExpectedOld
	}
	// The gate has already checked that the state is one of the three report states.
	return o.Reason == "protected_receipt_verified" && *o.MatchingTransitions == 1 &&
		o.ReceiptTarget != nil && *o.ReceiptTarget == o.Target && o.BranchTip != nil
}
