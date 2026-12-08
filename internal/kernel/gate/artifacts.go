package gate

import (
	"bytes"
	"crypto/sha256"
	"fmt"

	"github.com/lookmanrays/purser/internal/kernel/codec"
)

// stagedArtifacts gives tentative operations read access to their own writes.
type stagedArtifacts struct {
	ArtifactStore
	blobs map[string][]byte
}

func (s *stagedArtifacts) Put(data []byte) (string, error) {
	if len(data) > MaxProofBytes {
		return "", &codec.Error{Code: "too_large", Detail: "artifact exceeds MaxProofBytes"}
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	s.blobs[digest] = bytes.Clone(data)
	return digest, nil
}

func (s *stagedArtifacts) Get(digest string) ([]byte, error) {
	if data, ok := s.blobs[digest]; ok {
		return bytes.Clone(data), nil
	}
	return s.ArtifactStore.Get(digest)
}

func (s *stagedArtifacts) Has(digest string) (bool, error) {
	if _, ok := s.blobs[digest]; ok {
		return true, nil
	}
	return s.ArtifactStore.Has(digest)
}
