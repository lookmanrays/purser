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

var dataFiles = map[string]bool{"contracts/cli/exit-codes.yaml": true}

func main() { os.Exit(run(os.Args[1:], os.Stderr)) }

func evalRel(root, path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		abs = r
	}
	if rel, err := filepath.Rel(root, abs); err == nil {
		return filepath.ToSlash(rel)
	}
	return ""
}

func isSkipped(root, path string) bool {
	return strings.HasSuffix(path, ".draft.yaml") || strings.HasSuffix(path, ".draft.md") || dataFiles[evalRel(root, path)]
}

func run(args []string, stderr io.Writer) int {
	root, err := os.Getwd()
	for err == nil {
		if _, e := os.Stat(filepath.Join(root, "go.mod")); e == nil {
			break
		}
		if p := filepath.Dir(root); p == root {
			err = fmt.Errorf("go.mod not found")
		} else {
			root = p
		}
	}
	if err == nil {
		if r, e := filepath.EvalSymlinks(root); e == nil {
			root = r
		}
		if len(args) == 0 {
			args = []string{filepath.Join(root, "contracts")}
		}
	}
	var paths []string
	for i := 0; err == nil && i < len(args); i++ {
		arg := args[i]
		if info, sErr := os.Stat(arg); sErr == nil && info.IsDir() {
			if r, rErr := filepath.EvalSymlinks(arg); rErr == nil {
				arg = r
			}
		}
		err = filepath.WalkDir(arg, func(p string, d fs.DirEntry, wErr error) error {
			if wErr == nil && !d.IsDir() && (p == arg || strings.HasSuffix(d.Name(), ".yaml")) && !isSkipped(root, p) {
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
		if c, err := contract.Load(path); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			code = 1
		} else if c.Kind == "module" && len(rules) > 0 {
			errs, warns := checkDepguard(root, path, c, rules, modPath)
			rel := evalRel(root, path)
			if rel == "" || strings.HasPrefix(rel, "..") {
				rel = filepath.ToSlash(path)
			}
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
