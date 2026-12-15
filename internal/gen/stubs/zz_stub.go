// Package stubs generates stubs, test skeletons, and import rules from contracts.
package stubs

var unimplemented = func() { panic("unimplemented: P3-06") }

// Owner says who owns a generated file.
type Owner string

const (
	// Generated files carry the DO NOT EDIT header and are rewritten on every run.
	Generated Owner = "generated"
	// Author files are test skeletons. Callers write them only when absent.
	Author Owner = "author"
)

// File is one generated file.
type File struct {
	Path  string
	Data  []byte
	Owner Owner
}

// Options configure a run.
type Options struct {
	// ModulePath prefixes module-relative Go allowed_imports entries.
	ModulePath string
}

// Error is a generation failure with a stable code.
type Error struct {
	Code     string
	Contract string
	Detail   string
}

// Error returns "<code>: <contract>: <detail>".
func (*Error) Error() string {
	unimplemented()
	return ""
}

// Generate reads one contract file and returns its generated files.
func Generate(_ string, _ Options) ([]File, error) {
	unimplemented()
	return nil, nil
}
