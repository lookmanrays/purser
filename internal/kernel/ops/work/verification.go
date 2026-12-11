package work

import (
	"errors"
	"fmt"
	"reflect"

	"github.com/lookmanrays/purser/internal/kernel/artifacts"
	"github.com/lookmanrays/purser/internal/kernel/codec"
	"github.com/lookmanrays/purser/internal/kernel/gate"
)

func (a workAdmission) applyCriterion(o operator, data map[string]any) (gate.Outcome, error) {
	criterion := a.get(text(a.op, "obligation"), "Obligation")
	result := a.get(text(a.op, "result"), "Result")
	workID := text(criterion, "work")
	target := a.get(workID, "WorkItem")
	if criterion == nil || result == nil || target == nil {
		return reject("not_found")
	}
	if rejection := a.checkSupport(workID, false); rejection != nil {
		return gate.Outcome{Rejection: rejection}, nil
	}
	if result["work"] != criterion["work"] || a.op["result"] != target["result"] {
		return reject("invalid_transition")
	}
	if o.name == OpObligationWaive {
		if a.op["version"] != criterion["version"] {
			return reject("invalid_transition")
		}
		data["work"], data["generation"] = criterion["work"], target["generation"]
		data["candidate"], data["principal"] = target["candidate"], a.Binding.ActorID
		return o.emit(data)
	}
	if result["producer"] == criterion["observer"] || result["producer"] == criterion["verifier"] {
		return reject("forbidden")
	}
	for _, key := range []string{"work", "generation", "assignment", "producer", "candidate"} {
		data[key] = result[key]
	}
	for _, key := range []string{"observer", "verifier", "definition_sha256", "environment_sha256"} {
		data[key] = criterion[key]
	}
	data["criterion_version"] = criterion["version"]
	return o.emit(data)
}

func (a workAdmission) applyVerification(o operator, data map[string]any) (gate.Outcome, error) {
	run := a.get(text(a.op, "run"), "VerificationRun")
	if run == nil {
		return reject("not_found")
	}
	b := a.Binding
	if b.ActorID != run[b.Role] || b.ActorID == run["producer"] {
		return reject("forbidden")
	}
	data[b.Role] = b.ActorID
	if o.name == OpObservationRecord {
		w := b.Witness
		if w == nil || !reflect.DeepEqual(w.Candidate, run["candidate"]) ||
			artifacts.Digest(w.Definition) != run["definition_sha256"] ||
			artifacts.Digest(w.Environment) != run["environment_sha256"] {
			return reject("witness_mismatch")
		}
		digest, err := a.stageArtifacts(w.Definition, w.Environment, w.Artifact)
		if err != nil {
			return gate.Outcome{}, err
		}
		data["artifact_sha256"] = digest
		return o.emit(data)
	}

	observation := a.get(text(a.op, "observation"), "Observation")
	if observation == nil {
		return reject("not_found")
	}
	if observation["run"] != a.op["run"] || observation["observer"] != run["observer"] {
		return reject("witness_mismatch")
	}
	if err := a.verifyArtifacts(text(observation, "artifact_sha256"),
		text(run, "definition_sha256"), text(run, "environment_sha256")); err != nil {
		return gate.Outcome{}, err
	}
	return o.emit(data)
}

func (a workAdmission) verifyArtifacts(digests ...string) error {
	if a.Artifacts == nil {
		return &codec.Error{Code: "unavailable", Detail: "no artifact store"}
	}
	for _, digest := range digests {
		if _, err := a.Artifacts.Get(digest); err != nil {
			return artifactFailure("verify artifact "+digest, err)
		}
	}
	return nil
}

// stageArtifacts publishes each blob in order and returns the last digest.
func (a workAdmission) stageArtifacts(blobs ...[]byte) (string, error) {
	if a.Artifacts == nil {
		return "", &codec.Error{Code: "unavailable", Detail: "no artifact store"}
	}
	var digest string
	for _, blob := range blobs {
		var err error
		digest, err = a.Artifacts.Put(blob)
		if err != nil {
			return "", artifactFailure("stage artifact "+artifacts.Digest(blob), err)
		}
	}
	return digest, nil
}

func artifactFailure(detail string, err error) error {
	code := "unavailable"
	if ce, ok := errors.AsType[*codec.Error](err); ok && (ce.Code == "digest_mismatch" || ce.Code == "integrity_error") {
		code = "integrity_error"
	}
	return fmt.Errorf("%w: %w", &codec.Error{Code: code, Detail: detail}, err)
}
