package artifacts

var unimplemented = func() { panic("unimplemented: P1-04a") }

// MaxWitnessBytes is the maximum byte length allowed for a stored witness artifact.
const MaxWitnessBytes = 8 << 20

// Store persists content-addressed bytes by SHA-256 digest and verifies them on read.
type Store struct{}

// Open opens or initializes an artifact store rooted at dir.
func Open(_ string) (*Store, error) { unimplemented(); return nil, nil }

// Put writes data under its SHA-256 digest and returns the digest.
func (s *Store) Put(_ []byte) (string, error) { unimplemented(); return "", nil }

// Get reads and verifies the bytes for digest.
func (s *Store) Get(_ string) ([]byte, error) { unimplemented(); return nil, nil }

// Has reports whether an entry for digest exists in the store.
func (s *Store) Has(_ string) (bool, error) { unimplemented(); return false, nil }

// Digest returns the lowercase hex SHA-256 digest of data.
func Digest(_ []byte) string { unimplemented(); return "" }
