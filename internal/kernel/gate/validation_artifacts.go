package gate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
)

// validationArtifacts gives one validation call read access to existing
// artifacts and its own writes, without publishing any bytes.
type validationArtifacts struct {
	store   ArtifactStore
	written map[string][]byte
}

func (s *validationArtifacts) Put(data []byte) (string, error) {
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	if s.written == nil {
		s.written = make(map[string][]byte)
	}
	s.written[digest] = bytes.Clone(data)
	return digest, nil
}

func (s *validationArtifacts) Get(digest string) ([]byte, error) {
	if data, ok := s.written[digest]; ok {
		return bytes.Clone(data), nil
	}
	return s.store.Get(digest)
}

func (s *validationArtifacts) Has(digest string) (bool, error) {
	if _, ok := s.written[digest]; ok {
		return true, nil
	}
	return s.store.Has(digest)
}
