package git

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
)

// Lease is the opened, fenced repository directory (reference lease and Native).
type Lease struct {
	mu   sync.Mutex
	file *os.File
}

func openDirectory(path string) (*Lease, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, gitError("repository_unavailable", "open Git directory "+path, err)
	}
	return &Lease{file: file}, nil
}

// Open acquires a nonblocking lease on the repository named by b.
func Open(b Binding, write bool) (*Lease, error) {
	if err := ValidateBinding(b); err != nil {
		return nil, err
	}
	lease, err := openDirectory(b.GitDir)
	if err != nil {
		return nil, err
	}
	if err := lease.verify(b, write); err != nil {
		_ = lease.Close()
		return nil, err
	}
	return lease, nil
}

func (l *Lease) verify(b Binding, write bool) error {
	info, err := l.file.Stat()
	if err != nil {
		return gitError("repository_unavailable", "stat Git directory", err)
	}
	st := info.Sys().(*syscall.Stat_t)
	if int64(st.Dev) != b.Device || int64(st.Ino) != b.Inode ||
		int(st.Uid) != os.Geteuid() || st.Mode&0o7777 != 0o700 {
		return gitError("repository_instance_mismatch", "Git directory identity, owner or mode", nil)
	}
	if physical, err := filepath.EvalSymlinks(b.GitDir); err != nil {
		return gitError("repository_unavailable", "resolve Git directory", err)
	} else if physical != b.GitDir {
		return gitError("repository_instance_mismatch", "Git directory path is not canonical", nil)
	}
	mode, busy := syscall.LOCK_SH, "writer_may_still_apply"
	if write {
		mode, busy = syscall.LOCK_EX, "repository_busy"
	}
	if err := syscall.Flock(int(l.file.Fd()), mode|syscall.LOCK_NB); err != nil {
		if err == syscall.EWOULDBLOCK {
			return gitError(busy, "acquire Git directory lease", err)
		}
		return gitError("repository_unavailable", "lock Git directory", err)
	}
	const changed = "repository_configuration_changed"
	if hash, err := l.configHash(); err != nil {
		return err
	} else if hash != b.ConfigSHA256 {
		return gitError(changed, "Git config digest", nil)
	}
	for _, path := range []string{"commondir", "shallow", "info/grafts", "objects/info/alternates", "objects/info/http-alternates"} {
		if err := l.requireAbsent(path, changed); err != nil {
			return err
		}
	}
	if formats, err := l.output(nil, "rev-parse", "--is-bare-repository", "--show-object-format", "--show-ref-format"); err != nil {
		return err
	} else if string(formats) != "true\n"+b.Algorithm+"\nreftable\n" {
		return gitError(changed, "bare, object or reference format", nil)
	}
	return l.requireAbsent("reftable/tables.list.lock", "native_transaction_unfinished")
}

func (l *Lease) fdPath() string {
	return "/proc/self/fd/" + strconv.FormatUint(uint64(l.file.Fd()), 10)
}

func (l *Lease) configHash() (string, error) {
	file, err := os.OpenFile(l.fdPath()+"/config", os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", gitError("repository_unavailable", "open Git config", err)
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", gitError("repository_unavailable", "read Git config", err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func (l *Lease) requireAbsent(path, code string) error {
	_, err := os.Lstat(l.fdPath() + "/" + path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		code = "repository_unavailable"
	}
	return gitError(code, "inspect "+path, err)
}

// Close closes the descriptor without unlocking the open-file description
// that an already started Git process may still hold.
func (l *Lease) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.file.Close()
}
