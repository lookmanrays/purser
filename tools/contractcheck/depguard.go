package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/gobwas/glob"
	"github.com/gobwas/glob/syntax"
	"github.com/gobwas/glob/syntax/ast"
	"gopkg.in/yaml.v3"

	"github.com/lookmanrays/purser/internal/contract"
)

type compiledRule struct {
	name, mode     string
	posRaw         []string
	posGlobs, negs []glob.Glob
	allow, deny    []string
}

func loadDepguard(root string) ([]compiledRule, string, error) {
	modData, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return nil, "", err
	}
	var modPath string
	for line := range strings.SplitSeq(string(modData), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "module" {
			modPath = f[1]
			break
		}
	}
	cfgData, err := os.ReadFile(filepath.Join(root, ".golangci.yml"))
	if err != nil && !os.IsNotExist(err) {
		return nil, "", err
	}
	type rawRule struct {
		ListMode     string `yaml:"list-mode"`
		Files, Allow []string
		Deny         []struct{ Pkg string }
	}
	var cfg struct {
		Linters struct {
			Default         string
			Enable, Disable []string
			Settings        struct {
				Depguard struct{ Rules map[string]rawRule }
			}
		}
	}
	if err := yaml.Unmarshal(cfgData, &cfg); err != nil {
		return nil, "", err
	}
	if (!slices.Contains(cfg.Linters.Enable, "depguard") && cfg.Linters.Default != "all") || slices.Contains(cfg.Linters.Disable, "depguard") {
		return nil, modPath, nil
	}
	rawRules := cfg.Linters.Settings.Depguard.Rules
	if len(rawRules) == 0 {
		rawRules = map[string]rawRule{"Main": {Files: []string{"$all"}, Allow: []string{"$gostd"}}}
	}
	var stdPkgs []string
	var out []compiledRule
	slashRoot := filepath.ToSlash(root)
	repl := strings.NewReplacer("${config-path}", slashRoot, "${base-path}", slashRoot, "$all", "**/*.go", "$test", "**/*_test.go")
	for name, r := range rawRules {
		cr := compiledRule{name: name, mode: strings.ToLower(r.ListMode)}
		for _, f := range r.Files {
			p := repl.Replace(strings.TrimPrefix(f, "!"))
			g, err := glob.Compile(p, '/')
			if err != nil {
				return nil, "", fmt.Errorf("depguard rule %s glob %q: %w", name, p, err)
			}
			if strings.HasPrefix(f, "!") {
				cr.negs = append(cr.negs, g)
			} else {
				cr.posRaw, cr.posGlobs = append(cr.posRaw, p), append(cr.posGlobs, g)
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
			if b, err := exec.Command("go", "env", "GOROOT").Output(); err == nil {
				entries, _ := os.ReadDir(filepath.Join(strings.TrimSpace(string(b)), "src"))
				for _, e := range entries {
					if e.IsDir() && !slices.Contains([]string{"cmd", "internal", "vendor", "testdata"}, e.Name()) {
						*stdCache = append(*stdCache, e.Name())
					}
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
	files = append(files, slashDir+"/x.go")
	for _, cr := range rules {
		for _, p := range cr.posRaw {
			if filepath.ToSlash(filepath.Dir(p)) == slashDir && strings.HasSuffix(p, ".go") {
				if rn, err := syntax.Parse(filepath.Base(p)); err == nil {
					if w := slashDir + "/" + sampleNode(rn); !strings.HasSuffix(w, "_test.go") {
						files = append(files, w)
					}
				}
			}
		}
	}
	return files
}

func sampleNode(n *ast.Node) string {
	switch n.Kind {
	case ast.KindPattern:
		var s string
		for _, c := range n.Children {
			s += sampleNode(c)
		}
		return s
	case ast.KindAnyOf:
		if len(n.Children) > 0 {
			return sampleNode(n.Children[0])
		}
	case ast.KindText:
		return n.Value.(ast.Text).Text
	case ast.KindList:
		if l := n.Value.(ast.List); !l.Not && len(l.Chars) > 0 {
			return l.Chars[:1]
		}
		return "y"
	case ast.KindRange:
		if r := n.Value.(ast.Range); !r.Not {
			return string(r.Lo)
		}
		return "0"
	}
	return "x"
}

func checkDepguard(root, path string, c *contract.Contract, rules []compiledRule, modPath string) (errs, warns []string) {
	pkg, _ := c.Fields["package"].(string)
	contractImports := map[string]bool{}
	raw, _ := c.Fields["allowed_imports"].([]any)
	for _, item := range raw {
		if s, ok := item.(string); ok {
			if modPath != "" && !strings.HasPrefix(s, modPath+"/") {
				s = modPath + "/" + s
			}
			contractImports[s] = true
		}
	}
	var extras []string
	for _, f := range packageFiles(root, pkg, rules) {
		var active []compiledRule
		for _, cr := range rules {
			has := func(gs []glob.Glob) bool {
				return slices.ContainsFunc(gs, func(g glob.Glob) bool { return g.Match(f) })
			}
			if (len(cr.posGlobs) == 0 || has(cr.posGlobs)) && !has(cr.negs) {
				active = append(active, cr)
			}
		}
		if len(active) == 0 {
			continue
		}
		for imp := range contractImports {
			for _, cr := range active {
				if !importAllowed(cr, imp) {
					errs = append(errs, fmt.Sprintf("depguard rule %q forbids contract allowed_import %q (in %s)", cr.name, imp, path))
				}
			}
		}
		extras = append(extras, extraInternalImports(active, modPath+"/internal", modPath, contractImports)...)
	}
	slices.Sort(errs)
	if slices.Sort(extras); len(extras) > 0 {
		warns = append(warns, fmt.Sprintf("depguard allows more internal imports than contract (%s)", strings.Join(slices.Compact(extras), ", ")))
	}
	return slices.Compact(errs), warns
}

func extraInternalImports(active []compiledRule, internalPrefix, modPath string, contractImports map[string]bool) []string {
	allAllow := func(imp string) bool {
		return !slices.ContainsFunc(active, func(cr compiledRule) bool { return !importAllowed(cr, imp) })
	}
	var extras []string
	if !contractImports[internalPrefix] && allAllow(internalPrefix) {
		extras = append(extras, strings.TrimPrefix(internalPrefix, modPath+"/"))
	}
	loBound, hiBound := internalPrefix+"/", prefixUpper(internalPrefix+"/")
	pts := []string{loBound, hiBound}
	for _, cr := range active {
		for _, p := range append(slices.Clone(cr.allow), cr.deny...) {
			if exact, ok := strings.CutSuffix(p, "$"); ok {
				pts = append(pts, exact, exact+"\x00")
			} else {
				pts = append(pts, p, prefixUpper(p))
			}
		}
	}
	for imp := range contractImports {
		pts = append(pts, imp, imp+"\x00")
	}
	slices.Sort(pts)
	pts = slices.Compact(pts)
	for i := 0; i+1 < len(pts); i++ {
		lo, hi := pts[i], pts[i+1]
		if lo < loBound || lo >= hiBound {
			continue
		}
		base := strings.TrimRight(lo, "\x00")
		for _, c := range []string{lo, base + "-", base + "/a", base + "0", base + "a"} {
			if lo <= c && c < hi && !strings.ContainsRune(c, '\x00') && !strings.HasSuffix(c, "/") && !contractImports[c] {
				if allAllow(c) {
					extras = append(extras, strings.TrimPrefix(base, modPath+"/"))
				}
				break
			}
		}
	}
	return extras
}

func prefixUpper(p string) string {
	for b := []byte(p); len(b) > 0; b = b[:len(b)-1] {
		if b[len(b)-1] < 0xff {
			b[len(b)-1]++
			return string(b)
		}
	}
	return "\xff"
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
	}
	return false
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
