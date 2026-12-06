package artifacts

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/lookmanrays/purser/internal/kernel/codec"
)

func guard(t *testing.T) {
	if r := recover(); r != nil {
		t.Fatalf("panic: %v", r)
	}
}

func requireErrCode(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error code %q, got nil", want)
	}
	var ce *codec.Error
	if errors.As(err, &ce) && ce.Code == want {
		return
	}
	type coder interface{ Code() string }
	var c coder
	if errors.As(err, &c) && c.Code() == want {
		return
	}
	t.Fatalf("error %v does not have code %q", err, want)
}

// AC-4: An artifact whose bytes were altered on disk fails verification on read.
func TestAC4_ArtifactVerification(t *testing.T) {
	defer guard(t)

	t.Run("DigestAndRoundtrip", func(t *testing.T) {
		defer guard(t)
		dir := filepath.Join(t.TempDir(), "artifacts")
		st, err := Open(dir)
		if err != nil {
			t.Fatalf("Open(%q): %v", dir, err)
		}

		hello := []byte("hello")
		const wantHelloDigest = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
		if got := Digest(hello); got != wantHelloDigest {
			t.Fatalf("Digest(hello) = %q, want %q", got, wantHelloDigest)
		}

		dig, err := st.Put(hello)
		if err != nil {
			t.Fatalf("Put(hello): %v", err)
		}
		if dig != wantHelloDigest {
			t.Fatalf("Put(hello) digest = %q, want %q", dig, wantHelloDigest)
		}

		// Verify sharded layout <dir>/<aa>/<digest>
		storedPath := filepath.Join(dir, dig[:2], dig)
		if _, err := os.Stat(storedPath); err != nil {
			t.Fatalf("expected artifact file at %s: %v", storedPath, err)
		}

		// Idempotent Put
		dig2, err := st.Put(hello)
		if err != nil || dig2 != dig {
			t.Fatalf("second Put(hello) = (%q, %v), want (%q, nil)", dig2, err, dig)
		}

		has, err := st.Has(dig)
		if err != nil || !has {
			t.Fatalf("Has(%q) = (%v, %v), want (true, nil)", dig, has, err)
		}

		got, err := st.Get(dig)
		if err != nil {
			t.Fatalf("Get(%q): %v", dig, err)
		}
		if !bytes.Equal(got, hello) {
			t.Fatalf("Get(%q) = %q, want %q", dig, got, hello)
		}

		// Empty payload is allowed
		emptyDig, err := st.Put([]byte{})
		if err != nil {
			t.Fatalf("Put(empty): %v", err)
		}
		gotEmpty, err := st.Get(emptyDig)
		if err != nil || len(gotEmpty) != 0 {
			t.Fatalf("Get(empty) = (%v, %v), want (empty, nil)", gotEmpty, err)
		}
	})

	t.Run("AlteredOnDiskFailsDigestMismatch", func(t *testing.T) {
		defer guard(t)
		dir := filepath.Join(t.TempDir(), "artifacts")
		st, err := Open(dir)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		payload := []byte("immutable-witness-payload")
		dig, err := st.Put(payload)
		if err != nil {
			t.Fatalf("Put: %v", err)
		}

		storedPath := filepath.Join(dir, dig[:2], dig)
		if err := os.WriteFile(storedPath, []byte("corrupted-witness-payload"), 0o600); err != nil {
			t.Fatalf("corrupt artifact file: %v", err)
		}

		_, err = st.Get(dig)
		requireErrCode(t, err, "digest_mismatch")
	})

	t.Run("MissingReturnsNotFound", func(t *testing.T) {
		defer guard(t)
		dir := filepath.Join(t.TempDir(), "artifacts")
		st, err := Open(dir)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		sum := sha256.Sum256([]byte("missing-artifact"))
		missing := hex.EncodeToString(sum[:])

		has, err := st.Has(missing)
		if err != nil || has {
			t.Fatalf("Has(missing) = (%v, %v), want (false, nil)", has, err)
		}
		_, err = st.Get(missing)
		requireErrCode(t, err, "not_found")
	})

	t.Run("MaxWitnessBytesBoundary", func(t *testing.T) {
		defer guard(t)
		dir := filepath.Join(t.TempDir(), "artifacts")
		st, err := Open(dir)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}

		exact := make([]byte, MaxWitnessBytes)
		dig, err := st.Put(exact)
		if err != nil {
			t.Fatalf("Put(MaxWitnessBytes): %v", err)
		}
		got, err := st.Get(dig)
		if err != nil || len(got) != MaxWitnessBytes {
			t.Fatalf("Get(MaxWitnessBytes) = (len=%d, %v), want (len=%d, nil)", len(got), err, MaxWitnessBytes)
		}

		over := make([]byte, MaxWitnessBytes+1)
		overSum := sha256.Sum256(over)
		overDig := hex.EncodeToString(overSum[:])
		_, err = st.Put(over)
		requireErrCode(t, err, "too_large")

		has, err := st.Has(overDig)
		if err != nil || has {
			t.Fatalf("Has(over) = (%v, %v), want (false, nil)", has, err)
		}
	})
}
