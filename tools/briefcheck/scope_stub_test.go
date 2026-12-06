package main

import "testing"

func TestInScopeDirAcceptsStubBesideFileGlob(t *testing.T) {
	defer guard(t)
	write := []string{"internal/effects/git/broker*.go", "internal/effects/git/observe*.go"}
	if !inScopeDir("internal/effects/git/zz_stub.go", write) {
		t.Fatal("a stub in the directory of a filename glob was rejected")
	}
	if inScopeDir("internal/effects/zz_stub.go", write) {
		t.Fatal("a stub outside the glob's directory was accepted")
	}
	if inScopeDir("internal/other/zz_stub.go", []string{"internal/*/broker*.go"}) {
		t.Fatal("a stub was accepted for a glob that spans directories")
	}
	if !inScopeDir("internal/cli/zz_stub.go", []string{"internal/cli/register.go"}) {
		t.Fatal("a stub beside a literal path was rejected")
	}
}
