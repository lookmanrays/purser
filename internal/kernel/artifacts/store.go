package artifacts

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/lookmanrays/purser/internal/kernel/codec"
)

// MaxWitnessBytes bounds the size of a stored witness artifact.
const MaxWitnessBytes = 8 << 20

var sha256Digest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Store persists artifacts by SHA-256.
type Store struct{ dir string }

// Open opens or initializes the artifact store at dir.
func Open(dir string) (*Store, error) {
	if dir == "" {
		return nil, &codec.Error{Code: "unavailable", Detail: "empty artifact store directory"}
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return nil, fileError("resolve artifact store", err)
	}
	if err := os.MkdirAll(absolute, 0o700); err != nil {
		return nil, fileError("create artifact store", err)
	}
	return &Store{dir: absolute}, nil
}

// Put publishes data under its SHA-256 digest.
func (s *Store) Put(data []byte) (digest string, err error) {
	if len(data) > MaxWitnessBytes {
		return "", &codec.Error{Code: "too_large", Detail: "artifact exceeds MaxWitnessBytes"}
	}
	digest = Digest(data)
	_, err = s.Get(digest)
	if errors.Is(err, fs.ErrNotExist) {
		err = s.publish(digest, data)
		if err == nil {
			_, err = s.Get(digest)
		}
	}
	if err != nil {
		return "", err
	}
	// A retry can see a rename before the publishing writer syncs the shard.
	// Sync the namespace even when the file was already present.
	err = errors.Join(syncDir(filepath.Join(s.dir, digest[:2])), syncDir(s.dir), syncDir(filepath.Dir(s.dir)))
	return digest, fileError("sync artifact directories", err)
}

func (s *Store) publish(digest string, data []byte) error {
	shard := filepath.Join(s.dir, digest[:2])
	if err := os.MkdirAll(shard, 0o700); err != nil {
		return fileError("create artifact shard", err)
	}
	temp, err := os.CreateTemp(shard, ".stage-*")
	if err != nil {
		return fileError("stage artifact "+digest, err)
	}
	defer func() { _ = os.Remove(temp.Name()) }()

	_, writeErr := temp.Write(data)
	err = errors.Join(writeErr, temp.Sync(), temp.Close())
	if err == nil {
		// Writers of the same digest publish identical bytes. Rename makes the
		// staged file visible atomically to every reader.
		err = os.Rename(temp.Name(), filepath.Join(shard, digest))
	}
	return fileError("publish artifact "+digest, err)
}

// Get returns the bytes at digest after verifying their size and SHA-256.
func (s *Store) Get(digest string) ([]byte, error) {
	if !sha256Digest.MatchString(digest) {
		return nil, &codec.Error{Code: "invalid_input", Detail: "invalid artifact digest"}
	}
	var data []byte
	err := withFile(filepath.Join(s.dir, digest[:2], digest), func(f *os.File) error {
		var err error
		data, err = io.ReadAll(io.LimitReader(f, MaxWitnessBytes+1))
		return err
	})
	if err != nil {
		code := "unavailable"
		if errors.Is(err, fs.ErrNotExist) {
			code = "not_found"
		}
		return nil, fmt.Errorf("%w: %w", &codec.Error{Code: code, Detail: "read artifact " + digest}, err)
	}
	if len(data) > MaxWitnessBytes || Digest(data) != digest {
		return nil, &codec.Error{Code: "digest_mismatch", Detail: "verify artifact " + digest}
	}
	return data, nil
}

// Has reports whether digest identifies a present and verified artifact.
func (s *Store) Has(digest string) (bool, error) {
	_, err := s.Get(digest)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Digest returns the lowercase SHA-256 hex digest of data.
func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func syncDir(dir string) error {
	return withFile(dir, (*os.File).Sync)
}

func withFile(path string, action func(*os.File) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(action(f), f.Close())
}

func fileError(detail string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", &codec.Error{Code: "unavailable", Detail: detail}, err)
}
