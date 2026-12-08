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

func repoRel(root, path string) string {
	abs, _ := filepath.Abs(path)
	rootInfo, _ := os.Stat(root)
	match, _ := filepath.Rel(root, abs)
	for cur, prev := filepath.Dir(abs), ""; cur != prev; cur, prev = filepath.Dir(cur), cur {
		if info, err := os.Stat(cur); err == nil && rootInfo != nil && os.SameFile(info, rootInfo) {
			match, _ = filepath.Rel(cur, abs)
		}
	}
	return filepath.ToSlash(match)
}

func run(args []string, stderr io.Writer) int {
	root, _ := os.Getwd()
	for ; ; root = filepath.Dir(root) {
		if _, e := os.Stat(filepath.Join(root, "go.mod")); e == nil {
			break
		}
		if filepath.Dir(root) == root {
			_, _ = fmt.Fprintln(stderr, "contractcheck: go.mod not found")
			return 1
		}
	}
	if len(args) == 0 {
		args = []string{filepath.Join(root, "contracts")}
	}
	var paths []string
	seenPath := map[string]bool{}
	for _, arg := range args {
		if fi, sErr := os.Stat(arg); sErr == nil && fi.IsDir() && !strings.HasSuffix(arg, string(filepath.Separator)) {
			arg += string(filepath.Separator)
		}
		if err := filepath.WalkDir(arg, func(p string, d fs.DirEntry, wErr error) error {
			if wErr != nil || d.IsDir() {
				return wErr
			}
			if p != arg {
				if info, _ := os.Stat(p); (d.Type()&fs.ModeSymlink != 0 && info != nil && info.IsDir()) || (!strings.HasSuffix(d.Name(), ".yaml") && !strings.HasSuffix(d.Name(), ".yml")) {
					return nil
				}
			}
			rel := repoRel(root, p)
			if info, lErr := os.Lstat(p); strings.HasSuffix(p, ".draft.yaml") || strings.HasSuffix(p, ".draft.yml") || strings.HasSuffix(p, ".draft.md") ||
				(lErr == nil && info.Mode()&fs.ModeSymlink == 0 && dataFiles[rel]) {
				return nil
			}
			key := rel
			if key == "" || strings.HasPrefix(key, "..") {
				key, _ = filepath.Abs(p)
			}
			if !seenPath[key] {
				seenPath[key] = true
				paths = append(paths, p)
			}
			return nil
		}); err != nil {
			_, _ = fmt.Fprintf(stderr, "contractcheck: %v\n", err)
			return 1
		}
	}
	sort.Strings(paths)
	rules, modPath, err := loadDepguard(root)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "contractcheck: %v\n", err)
		return 1
	}
	code, seenIDs := 0, map[string]string{}
	for _, path := range paths {
		c, lErr := contract.Load(path)
		if lErr != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", lErr)
			code = 1
			continue
		}
		rel := repoRel(root, path)
		if rel == "" || strings.HasPrefix(rel, "..") {
			rel = filepath.ToSlash(path)
		}
		var errs, warns []string
		if prev, dup := seenIDs[c.ID]; dup {
			errs = append(errs, fmt.Sprintf("duplicate contract ID %q (already defined in %s)", c.ID, prev))
		} else {
			seenIDs[c.ID] = rel
		}
		if c.Kind == "module" && len(rules) > 0 {
			de, dw := checkDepguard(root, path, c, rules, modPath)
			errs, warns = append(errs, de...), append(warns, dw...)
		}
		for _, w := range warns {
			_, _ = fmt.Fprintf(stderr, "warning: %s: %s\n", rel, w)
		}
		for _, e := range errs {
			_, _ = fmt.Fprintf(stderr, "error: %s: %s\n", rel, e)
			code = 1
		}
	}
	return code
}
