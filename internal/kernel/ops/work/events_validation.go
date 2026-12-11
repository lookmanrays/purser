package work

import (
	"regexp"
	"strings"

	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/projection"
)

var workEventFields = []struct{ name, fields string }{
	{"WorkCreated", "commitment parent title"},
	{"CoverageSet", "coverage"},
	{"WorkAssigned", "commitment work executor generation"},
	{"ResultSubmitted", "commitment work assignment generation producer candidate"},
	{"ObligationSet", "commitment work version title observer verifier definition_sha256 environment_sha256"},
	{"RunOpened", "commitment work generation assignment result producer candidate obligation criterion_version observer verifier definition_sha256 environment_sha256"},
	{"ObservationRecorded", "commitment run observer artifact_sha256"},
	{"EvidenceRecorded", "commitment run observation verifier verdict"},
	{"ObligationWaived", "commitment obligation version work generation result candidate reason principal"},
	{"WorkAccepted", "outcome principal"},
	{"WorkClosed", "outcome"},
	{"WorkReopened", "state"},
	{"CommitmentSatisfied", ""},
	{"CommitmentReopened", ""},
}

var linkKinds = map[string]string{
	"work": "WorkItem", "parent": "WorkItem", "assignment": "Assignment", "result": "Result",
	"obligation": "Obligation", "run": "VerificationRun", "observation": "Observation",
}

var lowerHex = regexp.MustCompile(`^[0-9a-f]+$`)

// RegisterEvents installs the work event reducers on reg.
func RegisterEvents(reg *projection.Registry) error {
	for _, event := range workEventFields {
		keys := strings.Fields("id " + event.fields)
		if err := reg.Register(event.name, 1, reduceWorkEvent(event.name, keys)); err != nil {
			return err
		}
	}
	return reg.Register("WorkSupportUpdated", 1, reduceWorkSupportUpdated)
}

func validateWorkEvent(p projection.Projection, keys []string, data map[string]any, revision int64) error {
	if len(data) != len(keys) {
		return invalidWorkEvent(revision, "unexpected number of fields")
	}
	for _, key := range keys {
		if !validEventField(key, data[key]) {
			return invalidWorkEvent(revision, "invalid field "+key)
		}
	}
	for _, key := range keys {
		if kind := linkKinds[key]; kind != "" {
			target, found := p.Record(data[key].(string))
			if !found || target.Kind != kind || target.Commitment != data["commitment"] {
				return invalidWorkEvent(revision, "invalid "+key+" link")
			}
		}
	}
	return nil
}

func validEventField(key string, value any) bool {
	switch key {
	case "generation", "criterion_version", "version":
		number, ok := value.(int64)
		return ok && number > 0
	case "candidate":
		candidate, _ := value.(map[string]any)
		return validWorkCandidate(candidate)
	case "spec":
		return validSpec(value)
	case "coverage":
		coverage, _ := value.(map[string]any)
		return validWorkCoverage(coverage)
	}
	s, ok := value.(string)
	if !ok {
		return false
	}
	switch {
	case key == "outcome" || strings.HasSuffix(key, "_sha256"):
		return len(s) == 64 && lowerHex.MatchString(s)
	case key == "verdict":
		return s == "pass" || s == "fail" || s == "inconclusive"
	case key == "state":
		return s == "open" || s == "assigned" || s == "submitted"
	default:
		return true
	}
}

func validWorkCandidate(candidate map[string]any) bool {
	kind, _ := candidate["kind"].(string)
	algorithm, _ := candidate["algorithm"].(string)
	digest, _ := candidate["digest"].(string)
	if len(candidate) != 3 || !lowerHex.MatchString(digest) {
		return false
	}
	switch {
	case kind == "git.commit" && algorithm == "sha1":
		return len(digest) == 40
	case (kind == "git.commit" || kind == "artifact.bytes") && algorithm == "sha256":
		return len(digest) == 64
	default:
		return false
	}
}

func validWorkCoverage(coverage map[string]any) bool {
	k, hasK := coverage["k"]
	if len(coverage) != 2 || !hasK {
		return false
	}
	switch coverage["kind"] {
	case "all", "any":
		return k == nil
	case "k_of_n":
		count, ok := k.(int64)
		return ok && count > 0
	default:
		return false
	}
}

func invalidWorkEvent(revision int64, detail string) error {
	return &codec.Error{Code: "integrity_error", Revision: revision, Detail: detail}
}
