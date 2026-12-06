package git

import (
	"strings"

	"github.com/lookmanrays/purser/internal/kernel/codec"
)

type gitIntent struct {
	digest     string
	repository string
	resource   string
	effect     string
	old        gitCandidate
	target     gitCandidate
}

type gitCandidate struct {
	algorithm string
	oid       string
}

func parseIntent(value map[string]any) (gitIntent, error) {
	const code = "invalid_git_intent"
	if len(value) != 13 {
		return gitIntent{}, gitError(code, "intent must have thirteen fields", nil)
	}
	for _, key := range []string{"repository", "commitment", "work", "assignment", "slot", "effect", "grant"} {
		id, _ := value[key].(string)
		if !codec.ValidID(id) {
			return gitIntent{}, gitError(code, key+" must be a record ID", nil)
		}
	}
	resource, _ := value["resource"].(string)
	purpose, _ := value["purpose"].(string)
	if value["capability"] != "git.commit" || !strings.HasPrefix(resource, "refs/heads/") || purpose == "" {
		return gitIntent{}, gitError(code, "invalid capability, resource or purpose", nil)
	}
	var generation int64
	switch n := value["generation"].(type) {
	case int:
		generation = int64(n)
	case int64:
		generation = n
	}
	if generation <= 0 {
		return gitIntent{}, gitError(code, "generation must be a positive integer", nil)
	}
	old, ok := parseGitCandidate(value["expected_old"])
	if !ok {
		return gitIntent{}, gitError(code, "invalid expected_old commit", nil)
	}
	target, ok := parseGitCandidate(value["target"])
	if !ok {
		return gitIntent{}, gitError(code, "invalid target commit", nil)
	}
	digest, err := codec.Hash(codec.TagEffect, value)
	if err != nil {
		return gitIntent{}, gitError(code, "intent is not canonical JSON", err)
	}
	return gitIntent{
		digest: digest, repository: value["repository"].(string), resource: resource,
		effect: value["effect"].(string), old: old, target: target,
	}, nil
}

func parseGitCandidate(value any) (gitCandidate, bool) {
	object, ok := value.(map[string]any)
	if !ok || len(object) != 3 || object["kind"] != "git.commit" {
		return gitCandidate{}, false
	}
	algorithm, _ := object["algorithm"].(string)
	oid, _ := object["digest"].(string)
	return gitCandidate{algorithm: algorithm, oid: oid}, validOID(oid, algorithm)
}

func (intent gitIntent) checkScope(b Binding) error {
	if intent.repository != b.Repository || intent.resource != b.Resource {
		return gitError("repository_resource_mismatch", intent.repository+" "+intent.resource, nil)
	}
	if intent.old.algorithm != b.Algorithm || intent.target.algorithm != b.Algorithm {
		return gitError("object_format_mismatch", "expected "+b.Algorithm, nil)
	}
	return nil
}
