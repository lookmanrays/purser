package git

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// MinGitVersion is the minimum supported Git release.
const MinGitVersion = "2.45.0"

const gitSearchPath = "/bin:/usr/bin"

var gitEnvVars = []string{
	"PATH=" + gitSearchPath, "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1",
	"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_OPTIONAL_LOCKS=0",
	"GIT_ALLOW_PROTOCOL=", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1",
	"GIT_COMMITTER_NAME=Purser local broker", "GIT_COMMITTER_EMAIL=broker@purser.invalid",
}

// CheckGit checks that Git is available and meets MinGitVersion.
func CheckGit() (version string, err error) {
	out, _, err := runGit(nil, nil, []int{0}, "--version")
	if err != nil {
		return "", err
	}
	version, ok := strings.CutPrefix(strings.TrimSpace(string(out)), "git version ")
	var major, minor, patch int
	if n, err := fmt.Sscanf(version, "%d.%d.%d", &major, &minor, &patch); !ok || n != 3 || err != nil {
		return "", gitError("git_unavailable", "parse Git version", err)
	}
	if major < 2 || major == 2 && minor < 45 {
		return version, gitError("git_too_old", version+" requires "+MinGitVersion+" or newer", nil)
	}
	return version, nil
}

// Run executes Git with the opened directory as its working directory.
func (l *Lease) Run(stdin []byte, statuses []int, args ...string) (stdout []byte, status int, err error) {
	return runGit(l, stdin, statuses, args...)
}

func (l *Lease) output(stdin []byte, args ...string) ([]byte, error) {
	out, _, err := l.Run(stdin, []int{0}, args...)
	return out, err
}

func runGit(l *Lease, stdin []byte, statuses []int, args ...string) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if l != nil {
		args = append([]string{"--git-dir=.", "-c", "core.hooksPath=" + os.DevNull,
			"-c", "maintenance.auto=false", "-c", "gc.auto=0"}, args...)
	}
	executable, err := exec.LookPath("/bin/git")
	if err != nil {
		executable = "/usr/bin/git"
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Env, cmd.Stdin = gitEnvVars, bytes.NewReader(stdin)
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := startGit(l, cmd); err != nil {
		return nil, -1, gitError("git_unavailable", "start Git", err)
	}
	err = cmd.Wait()
	status := cmd.ProcessState.ExitCode()
	if ctx.Err() != nil {
		return nil, status, gitError("git_unavailable", "Git command timed out", ctx.Err())
	}
	if err != nil && status == 0 {
		return nil, status, gitError("git_unavailable", "wait for Git", err)
	}
	if !slices.Contains(statuses, status) || status == 0 && stderr.Len() != 0 {
		return nil, status, gitError("git_command_failed", fmt.Sprintf("Git exited %d: %s", status, strings.TrimSpace(stderr.String())), err)
	}
	return stdout.Bytes(), status, nil
}

func startGit(l *Lease, cmd *exec.Cmd) error {
	if l == nil {
		return cmd.Start()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	// Go changes cwd before remapping ExtraFiles. Use the inherited original
	// descriptor number for chdir and carry the same open file through exec.
	cmd.Dir = l.fdPath()
	cmd.ExtraFiles = []*os.File{l.file}
	return cmd.Start()
}

// IsCommit verifies that oid resolves to a Git commit.
func (l *Lease) IsCommit(oid string) error {
	out, err := l.output(nil, "cat-file", "-t", oid)
	if err != nil {
		return err
	}
	if string(out) != "commit\n" {
		return gitError("not_a_commit", oid, nil)
	}
	return nil
}

// Ancestor reports whether old is an ancestor of target.
func (l *Lease) Ancestor(old, target string) (bool, error) {
	_, status, err := l.Run(nil, []int{0, 1}, "merge-base", "--is-ancestor", old, target)
	return status == 0 && err == nil, err
}

// ChangedPaths returns sorted unique UTF-8 paths changed by newly reachable commits.
func (l *Lease) ChangedPaths(old, target string) ([]string, error) {
	commits, err := l.output(nil, "rev-list", target, "^"+old)
	if err != nil {
		return nil, err
	}
	raw, err := l.output(commits, "diff-tree", "--stdin", "--root", "-m", "-r", "--no-commit-id",
		"--name-only", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none")
	if err != nil {
		return nil, err
	}
	paths := []string{}
	for path := range bytes.SplitSeq(raw, []byte{0}) {
		if !utf8.Valid(path) {
			return nil, gitError("unrepresentable_git_path", "diff-tree path is not UTF-8", nil)
		}
		if len(path) != 0 {
			paths = append(paths, string(path))
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths), nil
}

// LogEntry holds one reflog entry's commit OID and message.
type LogEntry struct {
	OID     string
	Message string
}

// Log returns reflog entries for ref, oldest first.
func (l *Lease) Log(ref string) ([]LogEntry, error) {
	raw, err := l.output(nil, "reflog", "show", "--format=%H%x09%gs", "--no-color", ref, "--")
	if err != nil {
		return nil, err
	}
	lines := strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\r", "\n")
	entries := []LogEntry{}
	for line := range strings.Lines(lines) {
		oid, message, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		if !ok || !utf8.ValidString(message) || strings.ContainsFunc(oid, func(r rune) bool { return r > 127 }) {
			return nil, gitError("history_unreadable", fmt.Sprintf("%s row %d", ref, len(entries)+1), nil)
		}
		entries = append(entries, LogEntry{OID: oid, Message: message})
	}
	slices.Reverse(entries)
	return entries, nil
}

// Ref returns a direct ref's OID, with ok=false if it is missing.
func (l *Lease) Ref(ref string) (oid string, ok bool, err error) {
	if _, status, err := l.Run(nil, []int{0, 2}, "show-ref", "--exists", ref); err != nil || status == 2 {
		return "", false, err
	}
	_, status, err := l.Run(nil, []int{0, 1}, "symbolic-ref", "--quiet", "--no-recurse", ref)
	if err != nil {
		return "", false, err
	}
	if status == 0 {
		return "", false, gitError("symbolic_git_ref", ref, nil)
	}
	raw, err := l.output(nil, "show-ref", "--verify", "--hash", ref)
	return strings.TrimSpace(string(raw)), err == nil, err
}
