package git

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/lookmanrays/purser/internal/kernel/codec"
)

// Error carries the reference's machine code; observations record it as their reason.
type Error struct {
	Code   string
	Detail string
}

func (e *Error) Error() string {
	if e.Detail == "" {
		return e.Code
	}
	return e.Code + ": " + e.Detail
}

func gitError(code, detail string, cause error) error {
	err := &Error{Code: code, Detail: detail}
	if cause != nil {
		return fmt.Errorf("%w: %w", err, cause)
	}
	return err
}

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

// UnmarshalJSON requires the reference binding's exact field set and types.
func (b *Binding) UnmarshalJSON(data []byte) error {
	const code = "invalid_repository_binding"
	fields, err := codec.DecodeObject(data)
	if err != nil || len(fields) != 11 {
		return gitError(code, "binding JSON fields", err)
	}
	for name, value := range fields {
		if value == nil {
			return gitError(code, "null binding field "+name, nil)
		}
	}
	type wire Binding
	var decoded wire
	if err := json.Unmarshal(data, &decoded, json.RejectUnknownMembers(true)); err != nil {
		return gitError(code, "binding JSON types or keys", err)
	}
	*b = Binding(decoded)
	return nil
}

// Instance is codec.Hash(codec.Tag("git-repository"), the other ten keys).
func Instance(b Binding) (string, error) {
	return codec.Hash(codec.Tag("git-repository"), map[string]any{
		"v": b.V, "repository": b.Repository, "git_dir": b.GitDir,
		"device": b.Device, "inode": b.Inode, "resource": b.Resource,
		"algorithm": b.Algorithm, "initial_oid": b.InitialOID,
		"nonce": b.Nonce, "config_sha256": b.ConfigSHA256,
	})
}

// ValidateBinding checks the fields and digest of the trusted launcher's binding.
func ValidateBinding(b Binding) error {
	const code = "invalid_repository_binding"
	if b.V != 1 || !validResource(b.Repository, b.Resource) || !filepath.IsAbs(b.GitDir) ||
		!validOID(b.InitialOID, b.Algorithm) || !lowerHex(b.Nonce, 64) || !lowerHex(b.ConfigSHA256, 64) {
		return gitError(code, "malformed binding fields", nil)
	}
	instance, err := Instance(b)
	if err != nil || b.RepositoryInstance != instance {
		return gitError(code, "repository instance digest", err)
	}
	return nil
}

func validResource(repository, branch string) bool {
	return codec.ValidID(repository) && strings.HasPrefix(branch, "refs/heads/")
}

func validOID(oid, algorithm string) bool {
	return (algorithm == "sha1" && lowerHex(oid, 40)) ||
		(algorithm == "sha256" && lowerHex(oid, 64))
}

func lowerHex(value string, size int) bool {
	return len(value) == size && strings.IndexFunc(value, func(r rune) bool {
		return (r < '0' || r > '9') && (r < 'a' || r > 'f')
	}) < 0
}

// Initialize creates a new private bare reftable repository (reference initialize).
func Initialize(gitDir, repository, branch, sourceGitDir, initialOID string, candidates []string) (Binding, error) {
	if !validResource(repository, branch) {
		return Binding{}, gitError("invalid_repository_binding", "repository ID or branch prefix", nil)
	}
	path, err := canonicalTarget(gitDir)
	if err != nil {
		return Binding{}, gitError("repository_unavailable", "resolve repository parent", err)
	}
	algorithm, pack, err := stagingPack(sourceGitDir, branch, initialOID, candidates)
	if err != nil {
		return Binding{}, err
	}
	return initializePack(Binding{
		V: 1, Repository: repository, GitDir: path, Resource: branch,
		Algorithm: algorithm, InitialOID: initialOID,
	}, pack)
}

func canonicalTarget(path string) (string, error) {
	parent, name := filepath.Split(strings.TrimRight(path, "/"))
	for name == "." {
		parent, name = filepath.Split(strings.TrimRight(parent, "/"))
	}
	if !filepath.IsAbs(path) {
		parent = "/proc/self/cwd/" + parent
	}
	parent, err := filepath.EvalSymlinks("/" + strings.TrimLeft(parent, "/"))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, name), nil
}

func stagingPack(path, branch, initialOID string, candidates []string) (string, []byte, error) {
	physical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, gitError("repository_unavailable", "resolve staging Git directory", err)
	}
	source, err := openDirectory(physical)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = source.Close() }()
	out, err := source.output(nil, "rev-parse", "--show-object-format")
	if err != nil {
		return "", nil, err
	}
	algorithm := strings.TrimSpace(string(out))
	objects := append([]string{initialOID}, candidates...)
	for _, oid := range objects {
		if !validOID(oid, algorithm) {
			return "", nil, gitError("invalid_git_object", "OID for "+algorithm, nil)
		}
	}
	if _, err := source.output(nil, "check-ref-format", branch); err != nil {
		return "", nil, err
	}
	for _, oid := range objects {
		if err := source.IsCommit(oid); err != nil {
			return "", nil, err
		}
	}
	pack, err := source.output([]byte(strings.Join(objects, "\n")+"\n"), "pack-objects", "--stdout", "--revs")
	return algorithm, pack, err
}

func initializePack(b Binding, pack []byte) (result Binding, err error) {
	if err := os.Mkdir(b.GitDir, 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return Binding{}, gitError("repository_already_exists", b.GitDir, err)
		}
		return Binding{}, gitError("repository_unavailable", "create repository", err)
	}
	info, err := os.Lstat(b.GitDir)
	if err != nil {
		return Binding{}, gitError("repository_unavailable", "stat new repository", err)
	}
	defer func() {
		if err != nil {
			result = Binding{}
			if current, statErr := os.Lstat(b.GitDir); statErr == nil && os.SameFile(info, current) {
				err = errors.Join(err, os.RemoveAll(b.GitDir))
			}
		}
	}()
	repo, err := openDirectory(b.GitDir)
	if err != nil {
		return Binding{}, err
	}
	defer func() { _ = repo.Close() }()
	if opened, err := repo.file.Stat(); err != nil || !os.SameFile(info, opened) {
		return Binding{}, gitError("repository_unavailable", "verify new repository inode", err)
	}
	if _, err := repo.output(nil, "init", "-q", "--bare", "--template=", "--ref-format=reftable",
		"--object-format="+b.Algorithm, "."); err != nil {
		return Binding{}, err
	}
	for _, setting := range [][2]string{{"core.logAllRefUpdates", "always"},
		{"gc.reflogExpire", "never"}, {"gc.reflogExpireUnreachable", "never"}} {
		if _, err := repo.output(nil, "config", "--local", setting[0], setting[1]); err != nil {
			return Binding{}, err
		}
	}
	if _, err := repo.output(pack, "index-pack", "--strict", "--stdin"); err != nil {
		return Binding{}, err
	}
	stat := info.Sys().(*syscall.Stat_t)
	b.Device, b.Inode = int64(stat.Dev), int64(stat.Ino)
	b.ConfigSHA256, err = repo.configHash()
	if err != nil {
		return Binding{}, err
	}
	var nonce [32]byte
	_, _ = rand.Read(nonce[:])
	b.Nonce = hex.EncodeToString(nonce[:])
	b.RepositoryInstance, err = Instance(b)
	if err != nil {
		return Binding{}, gitError("invalid_repository_binding", "hash new repository identity", err)
	}
	_, err = repo.output(nil, "update-ref", "--create-reflog", "--no-deref", "-m",
		"purser.init "+b.RepositoryInstance, b.Resource, b.InitialOID, strings.Repeat("0", len(b.InitialOID)))
	return b, err
}
