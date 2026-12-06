package git

import (
	"errors"

	"github.com/lookmanrays/purser/internal/kernel/codec"
)

const receiptPrefix = "refs/purser/receipts/"

// Report is the fifteen-field observation; JSON keys and nulls exactly as the reference report.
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

// Observe reads the native evidence under a fresh shared lease.
func Observe(b Binding, value map[string]any, attempt string) (Report, error) {
	if !codec.ValidID(attempt) {
		return Report{}, gitError("invalid_attempt", "attempt must be a record ID", nil)
	}
	intent, err := parseIntent(value)
	if err != nil {
		return Report{}, err
	}
	report := newReport(b, intent, attempt)
	if err := observe(b, intent, &report); err != nil {
		if gitErr, ok := errors.AsType[*Error](err); ok {
			report.Reason = gitErr.Code
		}
	}
	return report, nil
}

func newReport(b Binding, intent gitIntent, attempt string) Report {
	return Report{
		IntentDigest: intent.digest, RepositoryInstance: b.RepositoryInstance, Attempt: attempt,
		State: "pending", Reason: "observation_incomplete", Repository: intent.repository,
		Resource: intent.resource, ExpectedOld: intent.old.oid, Target: intent.target.oid,
		ReceiptRef: receiptPrefix + intent.digest,
	}
}

func observe(b Binding, intent gitIntent, report *Report) error {
	if err := intent.checkScope(b); err != nil {
		return err
	}
	lease, err := Open(b, false)
	if err != nil {
		return err
	}
	defer func() { _ = lease.Close() }()
	return inspect(lease, b, report)
}

func inspect(lease *Lease, b Binding, report *Report) error {
	report.WriterQuiescent = true
	old, target := report.ExpectedOld, report.Target
	if err := lease.IsCommit(old); err != nil {
		return err
	}
	if err := lease.IsCommit(target); err != nil {
		return err
	}
	advance, err := strictAdvance(lease, old, target)
	if err != nil {
		return err
	}
	if !advance {
		return gitError("invalid_candidate_ancestry", old+" -> "+target, nil)
	}

	release, err := readHistory(lease, b, report)
	if err != nil {
		return err
	}
	if release == nil {
		if report.ReceiptTarget != nil {
			return gitError("receipt_history_inconsistent", report.ReceiptRef, nil)
		}
		if *report.BranchTip != old {
			return gitError("branch_precondition_changed", b.Resource, nil)
		}
		report.State, report.Reason = "confirmed_absent", "quiescent_no_application"
		return nil
	}
	if report.Attempt == "" {
		return gitError("receipt_already_exists", report.ReceiptRef, nil)
	}
	if release.attempt != report.Attempt {
		return gitError("receipt_attempt_mismatch", report.ReceiptRef, nil)
	}
	if release.old != old || release.entry.OID != target {
		return gitError("receipt_transition_mismatch", report.ReceiptRef, nil)
	}
	report.State, report.Reason = "confirmed_happened", "protected_receipt_verified"
	return nil
}

func strictAdvance(lease *Lease, old, target string) (bool, error) {
	if old == target {
		return false, nil
	}
	return lease.Ancestor(old, target)
}
