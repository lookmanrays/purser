package git

import (
	"fmt"
	"strings"

	"github.com/lookmanrays/purser/internal/kernel/codec"
)

type gitRelease struct {
	ref     string
	attempt string
	old     string
	entry   LogEntry
}

func readHistory(lease *Lease, b Binding, report *Report) (*gitRelease, error) {
	var err error
	report.BranchTip, err = readRef(lease, b.Resource)
	if err != nil {
		return nil, err
	}
	report.ReceiptTarget, err = readRef(lease, report.ReceiptRef)
	if err != nil {
		return nil, err
	}
	if report.BranchTip == nil {
		return nil, gitError("canonical_branch_missing", b.Resource, nil)
	}

	releases, err := branchReleases(lease, b, *report.BranchTip)
	if err != nil {
		return nil, err
	}
	var current *gitRelease
	var matching int64
	for i := range releases {
		if releases[i].ref == report.ReceiptRef {
			current = &releases[i]
			if current.attempt == report.Attempt {
				matching = 1
			}
			break
		}
	}
	report.MatchingTransitions = &matching

	if err := checkReceiptRefs(lease, releases); err != nil {
		return nil, err
	}
	for i := range releases {
		release := &releases[i]
		target := report.ReceiptTarget
		if release != current {
			target, err = readRef(lease, release.ref)
			if err != nil {
				return nil, err
			}
		}
		if target == nil || *target != release.entry.OID {
			return nil, gitError("receipt_target_mismatch", release.ref, nil)
		}
		entries, err := lease.Log(release.ref)
		if err != nil {
			return nil, err
		}
		if len(entries) != 1 || entries[0] != release.entry {
			return nil, gitError("receipt_history_inconsistent", release.ref, nil)
		}
	}
	report.HistoryIntact = true
	return current, nil
}

func branchReleases(lease *Lease, b Binding, tip string) ([]gitRelease, error) {
	entries, err := lease.Log(b.Resource)
	if err != nil {
		return nil, err
	}
	anchor := LogEntry{OID: b.InitialOID, Message: "purser.init " + b.RepositoryInstance}
	if len(entries) == 0 || entries[0] != anchor || entries[len(entries)-1].OID != tip {
		return nil, gitError("branch_history_incomplete", b.Resource, nil)
	}
	var releases []gitRelease
	seen := make(map[string]bool)
	for i, entry := range entries[1:] {
		old := entries[i].OID
		context := fmt.Sprintf("%s reflog entry %d", b.Resource, i+2)
		if !validOID(entry.OID, b.Algorithm) {
			return nil, gitError("unexpected_branch_transition", context, nil)
		}
		advance, err := strictAdvance(lease, old, entry.OID)
		if err != nil {
			return nil, err
		}
		if !advance {
			return nil, gitError("unexpected_branch_transition", context, nil)
		}
		if !strings.HasPrefix(entry.Message, "purser.") {
			continue
		}
		fields := strings.Split(entry.Message, " ")
		if len(fields) != 3 || fields[0] != "purser.effect" || !lowerHex(fields[1], 64) || !codec.ValidID(fields[2]) {
			return nil, gitError("unknown_branch_writer", context, nil)
		}
		if seen[fields[1]] {
			return nil, gitError("duplicate_intent_transition", context, nil)
		}
		seen[fields[1]] = true
		releases = append(releases, gitRelease{ref: receiptPrefix + fields[1], attempt: fields[2], old: old, entry: entry})
	}
	return releases, nil
}

func checkReceiptRefs(lease *Lease, releases []gitRelease) error {
	raw, err := lease.output(nil, "for-each-ref", "--format=%(refname)", receiptPrefix)
	if err != nil {
		return err
	}
	present := make(map[string]bool)
	for line := range strings.Lines(string(raw)) {
		ref := strings.TrimSuffix(line, "\n")
		if strings.ContainsFunc(ref, func(r rune) bool { return r > 127 }) {
			return gitError("history_unreadable", "non-ASCII receipt ref", nil)
		}
		present[ref] = true
	}
	if len(present) != len(releases) {
		return gitError("receipt_history_inconsistent", receiptPrefix, nil)
	}
	for _, release := range releases {
		if !present[release.ref] {
			return gitError("receipt_history_inconsistent", release.ref, nil)
		}
	}
	return nil
}

func readRef(lease *Lease, ref string) (*string, error) {
	oid, ok, err := lease.Ref(ref)
	if err != nil || !ok {
		return nil, err
	}
	return &oid, nil
}
