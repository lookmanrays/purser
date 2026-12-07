package view

import (
	"maps"
	"slices"
)

// Reads returns the records used to evaluate a work outcome, including
// unselected descendants and evidence that can block closure.
func (v *View) Reads(workID string) []string {
	if v.records[workID].Kind != "WorkItem" {
		return nil
	}
	read := make(map[string]struct{})
	visited := make(map[string]struct{})
	pending := []string{workID}
	for len(pending) != 0 {
		id := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if _, seen := visited[id]; seen {
			continue
		}
		visited[id] = struct{}{}
		read[id] = struct{}{}
		pending = append(pending, v.children[id]...)
		for _, support := range v.graph.Supports(id) {
			read[support] = struct{}{}
		}
		fields := v.fields(id)
		for _, field := range []string{"assignment", "result"} {
			addRead(read, text(fields, field))
		}
		for _, eid := range effectIDs(fields) {
			effect := v.fields(eid)
			addRead(read, eid)
			addRead(read, text(effect, "attempt"))
			addRead(read, text(effect, "observation"))
		}
		for _, oid := range v.obligations[id] {
			read[oid] = struct{}{}
			obligation := v.fields(oid)
			addRead(read, text(obligation, "waiver"))
			run := text(obligation, "current_run")
			addRead(read, run)
			for _, evidence := range v.evidence[run] {
				read[evidence] = struct{}{}
				addRead(read, text(v.fields(evidence), "observation"))
			}
		}
	}
	return slices.Sorted(maps.Keys(read))
}

func addRead(read map[string]struct{}, id string) {
	if id != "" {
		read[id] = struct{}{}
	}
}

// Artifacts returns the byte digests used by the basis and its selected child
// outcomes. Waived and unselected evidence contributes no artifact.
func (v *View) Artifacts(workID string) []string {
	digests := make(map[string]struct{})
	evaluated := make(map[string]evaluation)
	pending := []string{workID}
	for len(pending) != 0 {
		id := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		basis := v.evaluate(id, evaluated).basis
		if basis == nil {
			continue
		}
		candidate, _ := basis["candidate"].(map[string]any)
		if candidate["kind"] == "artifact.bytes" {
			digests[text(candidate, "digest")] = struct{}{}
		}
		for _, raw := range basis["witnesses"].([]any) {
			pending = append(pending, text(raw.(map[string]any), "work"))
		}
		for _, raw := range basis["effects"].([]any) {
			observation := v.fields(text(raw.(map[string]any), "observation"))
			digests[text(observation, "artifact_sha256")] = struct{}{}
		}
		for _, raw := range basis["obligations"].([]any) {
			witness := raw.(map[string]any)
			if evidence := text(witness, "evidence"); evidence != "" {
				run := v.fields(text(witness, "run"))
				observation := v.fields(text(v.fields(evidence), "observation"))
				digests[text(run, "definition_sha256")] = struct{}{}
				digests[text(run, "environment_sha256")] = struct{}{}
				digests[text(observation, "artifact_sha256")] = struct{}{}
			}
		}
	}
	return slices.Sorted(maps.Keys(digests))
}
