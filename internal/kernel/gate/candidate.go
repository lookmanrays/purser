package gate

import "regexp"

var lowercaseHex = regexp.MustCompile(`^[0-9a-f]+$`)

// ValidCandidate reports whether v is exactly {kind, algorithm, digest} with
// kind git.commit and algorithm sha1 (40 lowercase hex) or sha256 (64), or kind
// artifact.bytes and algorithm sha256 (64). Reference rules.candidate. P1-04.
func ValidCandidate(v any) bool {
	fields, _ := v.(map[string]any)
	digest, _ := fields["digest"].(string)
	kind, algorithm := fields["kind"], fields["algorithm"]
	return len(fields) == 3 && (kind == "git.commit" && algorithm == "sha1" && len(digest) == 40 ||
		(kind == "git.commit" || kind == "artifact.bytes") && algorithm == "sha256" && len(digest) == 64) &&
		lowercaseHex.MatchString(digest)
}
