// Package main implements the contractcheck CLI for validating contract files and depguard rules.
package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"gopkg.in/yaml.v3"

	"github.com/lookmanrays/purser/internal/contract"
)

type depguardRule struct {
	ListMode string   `yaml:"list-mode"`
	Files    []string `yaml:"files"`
	Allow    []string `yaml:"allow"`
	Deny     []string `yaml:"deny"`
}

func main() { os.Exit(run(os.Args[1:], os.Stderr)) }

func run(args []string, stderr io.Writer) int {
	cwd, err := os.Getwd()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "contractcheck: %v\n", err)
		return 1
	}
	root := findRepoRoot(cwd)
	if len(args) == 0 {
		args = []string{filepath.Join(root, "contracts")}
	}
	paths, err := collectPaths(args)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "contractcheck: %v\n", err)
		return 1
	}
	rules, modPath, err := loadDepguard(root)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "contractcheck: %v\n", err)
		return 1
	}
	exitCode := 0
	for _, path := range paths {
		if isDraft(path) {
			continue
		}
		c, err := contract.Load(path)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
			exitCode = 1
			continue
		}
		if c.Kind != "module" || len(rules) == 0 {
			continue
		}
		errs, warns := checkDepguard(path, c, rules, modPath)
		rel := path
		if r, err := filepath.Rel(root, path); err == nil && !strings.HasPrefix(r, "..") {
			rel = r
		}
		rel = filepath.ToSlash(rel)
		for _, w := range warns {
			_, _ = fmt.Fprintf(stderr, "warning: %s: %s\n", rel, w)
		}
		for _, e := range errs {
			_, _ = fmt.Fprintf(stderr, "error: %s: %s\n", rel, e)
			exitCode = 1
		}
	}
	return exitCode
}

func isDraft(path string) bool {
	return strings.HasSuffix(path, ".draft.yaml") || strings.HasSuffix(path, ".draft.md")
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
		if err := filepath.WalkDir(arg, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr == nil && !d.IsDir() && strings.HasSuffix(d.Name(), ".yaml") && !isDraft(p) {
				paths = append(paths, p)
			}
			return walkErr
		}); err != nil {
			return nil, err
		}
	}
	sort.Strings(paths)
	return paths, nil
}

func findRepoRoot(dir string) string {
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return dir
		}
		dir = parent
	}
}

func loadDepguard(root string) (map[string]depguardRule, string, error) {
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
	var cfg struct {
		Linters struct {
			Settings struct {
				Depguard struct {
					Rules map[string]depguardRule `yaml:"rules"`
				} `yaml:"depguard"`
			} `yaml:"settings"`
		} `yaml:"linters"`
	}
	if err := yaml.Unmarshal(cfgData, &cfg); err != nil {
		return nil, "", err
	}
	return cfg.Linters.Settings.Depguard.Rules, modPath, nil
}

func checkDepguard(path string, c *contract.Contract, rules map[string]depguardRule, modPath string) (errs, warns []string) {
	pkg, _ := c.Fields["package"].(string)
	sample := filepath.ToSlash(pkg) + "/x.go"
	var ruleNames []string
	for name, rule := range rules {
		for _, pat := range rule.Files {
			if !strings.HasPrefix(pat, "!") {
				if ok, _ := doublestar.Match(strings.TrimPrefix(pat, "${config-path}/"), sample); ok {
					ruleNames = append(ruleNames, name)
					break
				}
			}
		}
	}
	sort.Strings(ruleNames)
	contractImports := make(map[string]bool)
	var importList []string
	if raw, ok := c.Fields["allowed_imports"].([]any); ok {
		for _, item := range raw {
			if s, ok := item.(string); ok {
				if modPath != "" && !strings.HasPrefix(s, modPath+"/") {
					s = modPath + "/" + s
				}
				contractImports[s] = true
				importList = append(importList, s)
			}
		}
	}
	selfPkg, internalPrefix := modPath+"/"+pkg, modPath+"/internal"
	for _, name := range ruleNames {
		rule := rules[name]
		for _, imp := range importList {
			if !ruleAllows(rule, imp) {
				errs = append(errs, fmt.Sprintf("depguard rule %q forbids contract allowed_import %q (in %s)", name, imp, path))
			}
		}
		var extras []string
		if rule.ListMode != "strict" && len(rule.Allow) == 0 {
			extras = append(extras, "*")
		} else {
			for _, pat := range rule.Allow {
				if !strings.HasPrefix(pat, internalPrefix) {
					continue
				}
				if exact, ok := strings.CutSuffix(pat, "$"); ok {
					if exact != selfPkg && !contractImports[exact] {
						extras = append(extras, strings.TrimPrefix(exact, modPath+"/"))
					}
				} else {
					extras = append(extras, strings.TrimPrefix(pat, modPath+"/"))
				}
			}
		}
		if len(extras) > 0 {
			slices.Sort(extras)
			warns = append(warns, fmt.Sprintf("depguard rule %q allows more internal imports than contract (%s)", name, strings.Join(extras, ", ")))
		}
	}
	return errs, warns
}

func ruleAllows(rule depguardRule, imp string) bool {
	for _, pat := range rule.Deny {
		if matchPattern(pat, imp) {
			return false
		}
	}
	if rule.ListMode != "strict" && len(rule.Allow) == 0 {
		return true
	}
	for _, pat := range rule.Allow {
		if matchPattern(pat, imp) {
			return true
		}
	}
	return false
}

func matchPattern(pat, imp string) bool {
	if pat == "$gostd" {
		return !strings.Contains(strings.Split(imp, "/")[0], ".")
	}
	if !strings.HasPrefix(pat, "^") {
		pat = "^" + pat
	}
	re, err := regexp.Compile(pat)
	return err == nil && re.MatchString(imp)
}
