// Package main implements the contractcheck CLI for validating contract files and depguard rules.
package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lookmanrays/purser/internal/contract"
)

func main() { os.Exit(run(os.Args[1:], os.Stderr)) }

func run(args []string, stderr io.Writer) int {
	root, err := os.Getwd()
	for ; err == nil; root = filepath.Dir(root) {
		if _, e := os.Stat(filepath.Join(root, "go.mod")); e == nil || filepath.Dir(root) == root {
			break
		}
	}
	if err == nil && len(args) == 0 {
		args = []string{filepath.Join(root, "contracts")}
	}
	var paths []string
	for i := 0; err == nil && i < len(args); i++ {
		err = filepath.WalkDir(args[i], func(p string, d fs.DirEntry, wErr error) error {
			if wErr == nil && !d.IsDir() && (p == args[i] || (strings.HasSuffix(d.Name(), ".yaml") && !strings.HasSuffix(p, ".draft.yaml"))) {
				paths = append(paths, p)
			}
			return wErr
		})
	}
	var rules []compiledRule
	var modPath string
	if err == nil {
		sort.Strings(paths)
		rules, modPath, err = loadDepguard(root)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "contractcheck: %v\n", err)
		return 1
	}
	code := 0
	for _, path := range paths {
		if strings.HasSuffix(path, ".draft.yaml") || strings.HasSuffix(path, ".draft.md") {
			continue
		}
		if c, err := contract.Load(path); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			code = 1
		} else if c.Kind == "module" && len(rules) > 0 {
			errs, warns := checkDepguard(root, path, c, rules, modPath)
			if r, e := filepath.Rel(root, path); e == nil && !strings.HasPrefix(r, "..") {
				path = r
			}
			rel := filepath.ToSlash(path)
			for _, w := range warns {
				_, _ = fmt.Fprintf(stderr, "warning: %s: %s\n", rel, w)
			}
			for _, e := range errs {
				_, _ = fmt.Fprintf(stderr, "error: %s: %s\n", rel, e)
				code = 1
			}
		}
	}
	return code
}
