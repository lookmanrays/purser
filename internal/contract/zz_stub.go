// Package contract loads and validates Purser contract documents.
package contract

// Contract is a decoded Purser contract document.
type Contract struct {
	ID      string
	Kind    string
	Version int
	Status  string
	Owner   string
	Fields  map[string]any
}

// Error reports one validation failure at Key in Path.
type Error struct{ Path, Key, Message string }

var unimplemented = func() { panic("unimplemented: P0-04") }

// Error returns the validation failure.
func (*Error) Error() string {
	unimplemented()
	return ""
}

// Load decodes and validates the contract at the given path.
func Load(_ string) (*Contract, error) {
	unimplemented()
	return nil, nil
}

// Digest returns the lowercase SHA-256 of the file's exact bytes.
func Digest(_ string) (string, error) {
	unimplemented()
	return "", nil
}
