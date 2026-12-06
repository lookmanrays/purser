package git

// Stubs for P1-08b, from contracts/kernel/effects-git.yaml (parameter names
// blanked for the linter). The builder replaces this file with the
// implementation.

// unimplemented is a variable so static analysis does not treat the stubs as
// never returning.
var unimplemented = func() { panic("unimplemented: P1-08b") }

// MinGitVersion is the minimum Git version required for reftable support.
const MinGitVersion = "2.45.0"

// Error carries the reference's machine code; observations record it as their reason.
type Error struct {
	Code   string
	Detail string
}

// Error implements the error interface.
func (*Error) Error() string { unimplemented(); return "" }

// Binding is the launcher's saved record of one private repository; its JSON
// keys are exactly the reference binding's.
type Binding struct {
	V                  int64  `json:"v"` // 1
	Repository         string `json:"repository"`
	GitDir             string `json:"git_dir"` // absolute and canonical
	Device             int64  `json:"device"`
	Inode              int64  `json:"inode"`
	Resource           string `json:"resource"`  // refs/heads/...
	Algorithm          string `json:"algorithm"` // sha1 or sha256
	InitialOID         string `json:"initial_oid"`
	Nonce              string `json:"nonce"` // 64 lowercase hex, fresh
	ConfigSHA256       string `json:"config_sha256"`
	RepositoryInstance string `json:"repository_instance"` // Instance(b)
}

// Instance returns codec.Hash(codec.Tag("git-repository"), the other ten keys).
func Instance(_ Binding) (string, error) { unimplemented(); return "", nil }

// ValidateBinding checks that b is a well-formed repository binding.
func ValidateBinding(_ Binding) error { unimplemented(); return nil }

// CheckGit checks that Git is available and meets MinGitVersion.
func CheckGit() (string, error) { unimplemented(); return "", nil }

// Initialize creates a new private bare reftable repository.
func Initialize(_, _, _, _, _ string, _ []string) (Binding, error) {
	unimplemented()
	return Binding{}, nil
}

// Lease is the opened, fenced repository directory.
type Lease struct{}

// Open opens a fenced lease on the repository bound by b.
func Open(_ Binding, _ bool) (*Lease, error) { unimplemented(); return nil, nil }

// Close closes the lease descriptor without calling LOCK_UN.
func (*Lease) Close() error { unimplemented(); return nil }

// Run executes Git with the opened directory as its working directory.
func (*Lease) Run(_ []byte, _ []int, _ ...string) ([]byte, int, error) {
	unimplemented()
	return nil, 0, nil
}

// IsCommit verifies that oid refers to a commit object.
func (*Lease) IsCommit(_ string) error { unimplemented(); return nil }

// Ancestor reports whether old is an ancestor of target.
func (*Lease) Ancestor(_, _ string) (bool, error) { unimplemented(); return false, nil }

// ChangedPaths returns sorted unique UTF-8 paths changed by commits in target ^old.
func (*Lease) ChangedPaths(_, _ string) ([]string, error) { unimplemented(); return nil, nil }

// Log returns reflog entries for ref, oldest first.
func (*Lease) Log(_ string) ([]LogEntry, error) { unimplemented(); return nil, nil }

// Ref returns the direct commit OID for ref, or ok=false when missing.
func (*Lease) Ref(_ string) (string, bool, error) { unimplemented(); return "", false, nil }

// LogEntry holds one reflog entry's commit OID and message.
type LogEntry struct {
	OID     string
	Message string
}
