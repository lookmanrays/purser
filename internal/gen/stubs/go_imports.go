package stubs

import (
	"fmt"
	"go/ast"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
)

var goStdPkgs = strings.Fields("bufio bytes context crypto/sha256 encoding/hex encoding/json errors fmt io io/fs iter log/slog maps math net/http net/url os path path/filepath regexp slices sort strconv strings sync sync/atomic testing time unicode unicode/utf8")

func resolveGoImports(id, modPath string, allowed []string, specs []*ast.ImportSpec, declared map[string]bool, withTesting bool, nodes ...ast.Node) (string, string, error) {
	quals, iface, byBase, seen := map[string]bool{}, map[string][2]string{}, map[string][]string{}, map[string]string{}
	usedNames, testPkg := maps.Clone(declared), ""
	for _, node := range nodes {
		ast.Inspect(node, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if x, ok := sel.X.(*ast.Ident); ok && !declared[x.Name] {
					quals[x.Name] = true
				}
			}
			return true
		})
	}
	add := func(std bool, p, alias string) {
		key, bind := pick(std, "0", "1")+"\x00"+p+"\x00"+alias, pick(alias != "", alias, path.Base(p))
		seen[key], usedNames[bind] = strings.TrimSpace(fmt.Sprintf("%s %q", alias, p)), true
		if std && p == "testing" && !declared[bind] && bind != "t" && testPkg == "" {
			testPkg = bind
		}
	}
	for _, s := range specs {
		p, _ := strconv.Unquote(s.Path.Value)
		name, alias := path.Base(p), ""
		if s.Name != nil {
			name, alias = s.Name.Name, s.Name.Name
		}
		iface[name] = [2]string{alias, p}
	}
	for _, imp := range allowed {
		byBase[path.Base(imp)] = append(byBase[path.Base(imp)], imp)
	}
	for _, q := range slices.Sorted(maps.Keys(quals)) {
		switch ms, stdIdx := byBase[q], slices.IndexFunc(goStdPkgs, func(p string) bool { return path.Base(p) == q }); {
		case iface[q][1] != "":
			add(!strings.Contains(strings.Split(iface[q][1], "/")[0], "."), iface[q][1], iface[q][0])
		case len(ms) > 1:
			return "", "", genErr("ambiguous_import", id, fmt.Sprintf("qualifier %q matches %s", q, strings.Join(ms, ", ")))
		case len(ms) == 1 && modPath == "":
			return "", "", genErr("unresolved_import", id, fmt.Sprintf("qualifier %q requires Options.ModulePath", q))
		case len(ms) == 1:
			add(false, modPath+"/"+ms[0], "")
		case stdIdx >= 0:
			add(true, goStdPkgs[stdIdx], "")
		default:
			return "", "", genErr("unresolved_import", id, fmt.Sprintf("unknown qualifier %q", q))
		}
	}
	if withTesting && testPkg == "" {
		testPkg = "testing"
		for n := 1; usedNames[testPkg]; n++ {
			testPkg = fmt.Sprintf("testing%d", n)
		}
		add(true, "testing", pick(testPkg != "testing", testPkg, ""))
	}
	keys := slices.Sorted(maps.Keys(seen))
	if len(keys) == 0 {
		return "", testPkg, nil
	}
	if len(keys) == 1 {
		return "import " + seen[keys[0]], testPkg, nil
	}
	lines := make([]string, len(keys))
	for i, k := range keys {
		lines[i] = pick(i > 0 && keys[i-1][0] != k[0], "\n\t", "\t") + seen[k]
	}
	return "import (\n" + strings.Join(lines, "\n") + "\n)", testPkg, nil
}
