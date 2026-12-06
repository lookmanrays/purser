// Package main implements the contractcheck CLI for validating contract files and depguard rules.
package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"gopkg.in/yaml.v3"

	"github.com/lookmanrays/purser/internal/contract"
)

type compiledRule struct {
	name, mode                      string
	posFiles, negFiles, allow, deny []string
}

func main() { os.Exit(run(os.Args[1:], os.Stderr)) }

func run(args []string, stderr io.Writer) int {
	root, err := os.Getwd()
	for ; err == nil; root = filepath.Dir(root) {
		if _, stErr := os.Stat(filepath.Join(root, "go.mod")); stErr == nil || filepath.Dir(root) == root {
			break
		}
	}
	if err == nil && len(args) == 0 {
		args = []string{filepath.Join(root, "contracts")}
	}
	var paths []string
	var rules []compiledRule
	var modPath string
	if err == nil {
		paths, err = collectPaths(args)
	}
	if err == nil {
		rules, modPath, err = loadDepguard(root)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "contractcheck: %v\n", err)
		return 1
	}
	code := 0
	for _, path := range paths {
		if isDraft(path) {
			continue
		}
		c, err := contract.Load(path)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			code = 1
			continue
		}
		if c.Kind != "module" || len(rules) == 0 {
			continue
		}
		errs, warns := checkDepguard(root, path, c, rules, modPath)
		rel := filepath.ToSlash(path)
		if r, err := filepath.Rel(root, path); err == nil && !strings.HasPrefix(r, "..") {
			rel = filepath.ToSlash(r)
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

func isDraft(p string) bool {
	return strings.HasSuffix(p, ".draft.yaml") || strings.HasSuffix(p, ".draft.md")
}

func collectPaths(args []string) ([]string, error) {
	var paths []string
	for _, arg := range args {
		info, err := os.Stat(arg)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			paths = append(paths, arg)
			continue
		}
		if err := filepath.WalkDir(arg, func(p string, d fs.DirEntry, wErr error) error {
			if wErr == nil && !d.IsDir() && strings.HasSuffix(d.Name(), ".yaml") && !isDraft(p) {
				paths = append(paths, p)
			}
			return wErr
		}); err != nil {
			return nil, err
		}
	}
	sort.Strings(paths)
	return paths, nil
}

func loadDepguard(root string) ([]compiledRule, string, error) {
	modData, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return nil, "", err
	}
	var modPath string
	for _, line := range strings.Split(string(modData), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "module" {
			modPath = f[1]
			break
		}
	}
	cfgData, err := os.ReadFile(filepath.Join(root, ".golangci.yml"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, modPath, nil
		}
		return nil, "", err
	}
	type rawRule struct {
		ListMode     string `yaml:"list-mode"`
		Files, Allow []string
		Deny         []struct{ Pkg, Desc string }
	}
	var cfg struct {
		Linters struct {
			Settings struct {
				Depguard struct{ Rules map[string]rawRule }
			}
		}
	}
	if err := yaml.Unmarshal(cfgData, &cfg); err != nil {
		return nil, "", err
	}
	var stdPkgs []string
	var out []compiledRule
	slashRoot := filepath.ToSlash(root)
	for name, r := range cfg.Linters.Settings.Depguard.Rules {
		cr := compiledRule{name: name, mode: strings.ToLower(r.ListMode)}
		for _, f := range r.Files {
			neg := strings.HasPrefix(f, "!")
			f = strings.ReplaceAll(strings.ReplaceAll(strings.TrimPrefix(f, "!"), "${config-path}", slashRoot), "${base-path}", slashRoot)
			switch f {
			case "$all":
				f = "**/*.go"
			case "$test":
				f = "**/*_test.go"
			}
			if neg {
				cr.negFiles = append(cr.negFiles, f)
			} else {
				cr.posFiles = append(cr.posFiles, f)
			}
		}
		denyPkgs := make([]string, len(r.Deny))
		for i, d := range r.Deny {
			denyPkgs[i] = d.Pkg
		}
		cr.allow, cr.deny = expandPkgs(r.Allow, &stdPkgs), expandPkgs(denyPkgs, &stdPkgs)
		out = append(out, cr)
	}
	slices.SortFunc(out, func(a, b compiledRule) int { return strings.Compare(a.name, b.name) })
	return out, modPath, nil
}

func expandPkgs(pkgs []string, stdCache *[]string) []string {
	var out []string
	for _, p := range pkgs {
		if p != "$gostd" {
			out = append(out, p)
			continue
		}
		if *stdCache == nil {
			gr := os.Getenv("GOROOT")
			if gr == "" {
				b, _ := exec.Command("go", "env", "GOROOT").Output()
				gr = strings.TrimSpace(string(b))
			}
			entries, _ := os.ReadDir(filepath.Join(gr, "src"))
			for _, e := range entries {
				if e.IsDir() {
					*stdCache = append(*stdCache, e.Name())
				}
			}
		}
		out = append(out, *stdCache...)
	}
	sort.Strings(out)
	return out
}

func packageFiles(root, pkg string, rules []compiledRule) []string {
	slashDir := filepath.ToSlash(filepath.Join(root, pkg))
	var files []string
	entries, _ := os.ReadDir(filepath.Join(root, pkg))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") && !strings.HasSuffix(e.Name(), "_test.go") {
			files = append(files, slashDir+"/"+e.Name())
		}
	}
	if len(files) > 0 {
		return files
	}
	files = []string{slashDir + "/x.go"}
	for _, cr := range rules {
		for _, p := range cr.posFiles {
			if filepath.ToSlash(filepath.Dir(p)) == slashDir && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
				files = append(files, p)
			}
		}
	}
	return files
}

func matchAny(globs []string, file string) bool {
	return slices.ContainsFunc(globs, func(g string) bool { ok, _ := doublestar.Match(g, file); return ok })
}

func checkDepguard(root, path string, c *contract.Contract, rules []compiledRule, modPath string) (errs, warns []string) {
	pkg, _ := c.Fields["package"].(string)
	files := packageFiles(root, pkg, rules)
	contractImports, importList := map[string]bool{}, []string{}
	if raw, ok := c.Fields["allowed_imports"].([]any); ok {
		for _, item := range raw {
			if s, ok := item.(string); ok {
				if modPath != "" && !strings.HasPrefix(s, modPath+"/") {
					s = modPath + "/" + s
				}
				contractImports[s], importList = true, append(importList, s)
			}
		}
	}
	selfPkg, internalPrefix := modPath+"/"+pkg, modPath+"/internal"
	for _, cr := range rules {
		if !slices.ContainsFunc(files, func(f string) bool {
			return (len(cr.posFiles) == 0 || matchAny(cr.posFiles, f)) && !matchAny(cr.negFiles, f)
		}) {
			continue
		}
		for _, imp := range importList {
			if !importAllowed(cr, imp) {
				errs = append(errs, fmt.Sprintf("depguard rule %q forbids contract allowed_import %q (in %s)", cr.name, imp, path))
			}
		}
		var extras []string
		if importAllowed(cr, internalPrefix+"/__contractcheck_probe__") {
			extras = append(extras, "*")
		}
		for _, pat := range cr.allow {
			if !strings.HasPrefix(pat, internalPrefix) {
				continue
			}
			if exact, ok := strings.CutSuffix(pat, "$"); ok {
				if exact != selfPkg && !contractImports[exact] && importAllowed(cr, exact) {
					extras = append(extras, strings.TrimPrefix(exact, modPath+"/"))
				}
			} else if importAllowed(cr, strings.TrimSuffix(pat, "/")+"/__contractcheck_probe__") || (pat != selfPkg && !contractImports[pat] && importAllowed(cr, pat)) {
				extras = append(extras, strings.TrimPrefix(pat, modPath+"/"))
			}
		}
		if len(extras) > 0 {
			slices.Sort(extras)
			warns = append(warns, fmt.Sprintf("depguard rule %q allows more internal imports than contract (%s)", cr.name, strings.Join(slices.Compact(extras), ", ")))
		}
	}
	return errs, warns
}

func importAllowed(cr compiledRule, imp string) bool {
	inAllow, aIdx := strInPrefixList(imp, cr.allow)
	inDeny, dIdx := strInPrefixList(imp, cr.deny)
	switch cr.mode {
	case "", "original":
		return (len(cr.allow) == 0 || inAllow) && !inDeny
	case "strict":
		return inAllow && (!inDeny || len(cr.allow[aIdx]) > len(cr.deny[dIdx]))
	case "lax":
		return !inDeny || (inAllow && len(cr.allow[aIdx]) > len(cr.deny[dIdx]))
	default:
		return false
	}
}

func strInPrefixList(s string, list []string) (bool, int) {
	idx := sort.Search(len(list), func(i int) bool { return strings.TrimRight(list[i], "$") > s }) - 1
	if idx == -1 {
		return false, -1
	}
	ioc := list[idx]
	if strings.HasSuffix(ioc, "$") {
		return s == ioc[:len(ioc)-1], idx
	}
	if !strings.ContainsAny(ioc, "./") && strings.ContainsRune(s, '.') {
		return false, idx
	}
	return strings.HasPrefix(s, ioc), idx
}
