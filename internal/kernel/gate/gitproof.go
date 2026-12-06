package gate

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/lookmanrays/purser/internal/kernel/codec"
)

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
func (o GitObservation) Object() map[string]any {
	return map[string]any{
		"intent_digest": o.IntentDigest, "repository_instance": o.RepositoryInstance,
		"attempt": o.Attempt, "state": o.State, "reason": o.Reason,
		"repository": o.Repository, "resource": o.Resource,
		"expected_old": o.ExpectedOld, "target": o.Target, "branch_tip": proofValue(o.BranchTip),
		"receipt_ref": o.ReceiptRef, "receipt_target": proofValue(o.ReceiptTarget),
		"writer_quiescent": o.WriterQuiescent, "history_intact": o.HistoryIntact,
		"matching_transitions": proofValue(o.MatchingTransitions),
	}
}

func proofValue[T string | int64](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

// ValidBranch is effectpolicy.branch: an exact canonical refs/heads/ ref. P1-08g.
func ValidBranch(s string) bool {
	name, ok := strings.CutPrefix(s, "refs/heads/")
	if !ok || strings.HasSuffix(name, ".") || strings.Contains(name, "..") || strings.Contains(name, "@{") ||
		strings.ContainsAny(name, "~^:?*[\\") || strings.IndexFunc(name, func(r rune) bool { return r <= 32 || r == 127 }) >= 0 {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

// ValidGitPaths is effectpolicy.git_paths: sorted, unique, repository-relative
// paths with no NUL and no empty, "." or ".." segment. P1-08g.
func ValidGitPaths(paths []string) bool {
	for i, path := range paths {
		if strings.ContainsRune(path, 0) || i > 0 && paths[i-1] >= path {
			return false
		}
		for part := range strings.SplitSeq(path, "/") {
			if part == "" || part == "." || part == ".." {
				return false
			}
		}
	}
	return true
}

func validGitProofs(b Binding) bool {
	if p := b.GitPreparation; p != nil {
		return b.GitObservation == nil && (b.Role == "executor" || b.Role == "broker") &&
			validHex(p.IntentDigest, 64) && validHex(p.RepositoryInstance, 64) && ValidGitPaths(p.ChangedPaths)
	}
	if o := b.GitObservation; o != nil {
		return b.Witness == nil && b.Role == "observer" && o.valid()
	}
	return true
}

func (o GitObservation) valid() bool {
	return validHex(o.IntentDigest, 64) && validHex(o.RepositoryInstance, 64) &&
		codec.ValidID(o.Attempt) && codec.ValidID(o.Repository) && ValidBranch(o.Resource) &&
		(o.State == "confirmed_happened" || o.State == "confirmed_absent" || o.State == "pending") &&
		strings.TrimFunc(o.Reason, referenceSpace) != "" && validOID(o.ExpectedOld) && validOID(o.Target) &&
		(o.BranchTip == nil || validHex(*o.BranchTip, len(o.Target))) &&
		(o.ReceiptTarget == nil || validHex(*o.ReceiptTarget, len(o.Target))) &&
		(o.MatchingTransitions == nil || *o.MatchingTransitions >= 0)
}

func validHex(s string, size int) bool { return len(s) == size && lowercaseHex.MatchString(s) }

func validOID(s string) bool { return validHex(s, 40) || validHex(s, 64) }

// Freeze the typed proof before the write reservation and check its wire values,
// as the reference does with a canonical round trip.
func freezeGitProofs(b Binding) (Binding, error) {
	if p := b.GitPreparation; p != nil {
		frozen := *p
		frozen.ChangedPaths = slices.Clone(p.ChangedPaths)
		for _, path := range frozen.ChangedPaths {
			if !utf8.ValidString(path) {
				return Binding{}, &codec.Error{Code: "invalid_input", Detail: "Git preparation path is not UTF-8"}
			}
		}
		b.GitPreparation = &frozen
	}
	if o := b.GitObservation; o != nil {
		frozen := *o
		if o.BranchTip != nil {
			frozen.BranchTip = new(*o.BranchTip)
		}
		if o.ReceiptTarget != nil {
			frozen.ReceiptTarget = new(*o.ReceiptTarget)
		}
		if o.MatchingTransitions != nil {
			frozen.MatchingTransitions = new(*o.MatchingTransitions)
		}
		if _, err := codec.Encode(frozen.Object()); err != nil {
			return Binding{}, fmt.Errorf("%w: %w", &codec.Error{Code: "invalid_input", Detail: "encode Git observation"}, err)
		}
		b.GitObservation = &frozen
	}
	return b, nil
}
