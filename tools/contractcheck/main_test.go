package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/lookmanrays/purser/contracts/format"
	"github.com/lookmanrays/purser/internal/contract"
)

func TestContractCheckRepoContracts(t *testing.T) {
	var stderr bytes.Buffer
	if code := run(nil, &stderr); code != 0 {
		t.Fatalf("run(nil) = %d, want 0\nstderr:\n%s", code, stderr.String())
	}
}

func TestContractCheckDraftAndInvalid(t *testing.T) {
	dir := t.TempDir()
	draft := filepath.Join(dir, "sample.draft.yaml")
	if err := os.WriteFile(draft, []byte("not: a contract"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run([]string{dir}, &stderr); code != 0 {
		t.Fatalf("draft file in dir should be skipped, got %d: %s", code, stderr.String())
	}
	if code := run([]string{draft}, &stderr); code != 0 {
		t.Fatalf("explicit draft file should be skipped, got %d: %s", code, stderr.String())
	}

	invalid := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(invalid, []byte("kind: unknown\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if code := run([]string{invalid}, &stderr); code != 1 {
		t.Fatalf("invalid contract = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "error:") {
		t.Fatalf("expected error output, got %q", stderr.String())
	}

	stderr.Reset()
	if code := run([]string{filepath.Join(dir, "missing.yaml")}, &stderr); code != 1 {
		t.Fatalf("missing file = %d, want 1", code)
	}
}

func TestContractCheckDepguard(t *testing.T) {
	var stderr bytes.Buffer
	if code := run([]string{filepath.Join("..", "..", "contracts", "kernel", "codec.yaml")}, &stderr); code != 0 {
		t.Fatalf("codec.yaml = %d, want 0: %s", code, stderr.String())
	}
	if strings.Contains(strings.ToLower(stderr.String()), "warn") {
		t.Fatalf("unexpected warning for codec.yaml: %s", stderr.String())
	}

	stderr.Reset()
	if code := run([]string{filepath.Join("..", "..", "contracts", "kernel", "ops-work.yaml")}, &stderr); code != 0 {
		t.Fatalf("ops-work.yaml = %d, want 0: %s", code, stderr.String())
	}
	if !strings.Contains(strings.ToLower(stderr.String()), "warn") {
		t.Fatalf("expected warning for ops-work.yaml, got %q", stderr.String())
	}

	stderr.Reset()
	if code := run([]string{filepath.Join("..", "..", "internal", "contract", "testdata", "depguard-forbidden.yaml")}, &stderr); code != 1 {
		t.Fatalf("depguard-forbidden.yaml = %d, want 1: %s", code, stderr.String())
	}
}

func TestPublishedSchemaStandardDraft2020(t *testing.T) {
	var doc any
	if err := json.Unmarshal(format.ContractV1Schema, &doc); err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	const url = "purser://format/contract-v1.schema.json"
	if err := c.AddResource(url, doc); err != nil {
		t.Fatal(err)
	}
	sch, err := c.Compile(url)
	if err != nil {
		t.Fatal(err)
	}
	for _, badVec := range []string{" ", "\u00a0", "\u2003", "\v", "\ufeff"} {
		bad := map[string]any{
			"contract": "demo.fn", "kind": "function", "version": 1, "status": "draft",
			"package": "internal/demo", "owner": "P0-04", "summary": "Demo.",
			"interface": map[string]any{"go": "func F()"},
			"vectors":   []any{badVec},
		}
		if err := sch.Validate(bad); err == nil {
			t.Fatalf("standard Draft 2020-12 schema accepted blank vector %q", badVec)
		}
	}
	badMod := map[string]any{
		"contract": "demo.mod", "kind": "module", "version": 1, "status": "draft",
		"package": "internal/demo", "layer": "tools", "allowed_imports": []any{},
		"owner": "P0-04", "summary": "Mod.",
		"interface": map[string]any{"go": "func F()"},
		"functions": []any{map[string]any{"name": "F"}},
	}
	if err := sch.Validate(badMod); err == nil {
		t.Fatal("standard Draft 2020-12 schema accepted module function without examples")
	}
	if docMap, ok := doc.(map[string]any); ok {
		props, _ := docMap["properties"].(map[string]any)
		pkgProp, _ := props["package"].(map[string]any)
		if pat, _ := pkgProp["pattern"].(string); pat != pkgPathRE.String() {
			t.Fatalf("schema package pattern %q != depguard pkgPathRE %q", pat, pkgPathRE.String())
		}
	}
	badPkgs := []string{"internal/source ", " internal/source", "internal /source", "../source", "./source", ".", "..", "internal/../source", "/internal/source", "internal/source/", "internal//source", "github.com/example/pkg", "api.v1/sub", "-pkg", "-", "internal/-sub", "internal/-", "internal/math++", "internal/a~b"}
	for _, badPkg := range badPkgs {
		badPkgDoc := map[string]any{
			"contract": "demo.mod", "kind": "module", "version": 1, "status": "draft",
			"package": badPkg, "layer": "tools", "allowed_imports": []any{},
			"owner": "P0-04", "summary": "Mod.",
			"interface": map[string]any{"go": "func F()"},
		}
		if err := sch.Validate(badPkgDoc); err == nil {
			t.Fatalf("standard Draft 2020-12 schema accepted invalid package %q", badPkg)
		}
	}
	goodPkgs := []string{"a", "internal/a", "_internal/pkg_1", "internal/v1.0", "internal/sub-pkg"}
	for _, goodPkg := range goodPkgs {
		goodPkgDoc := map[string]any{
			"contract": "demo.mod", "kind": "module", "version": 1, "status": "draft",
			"package": goodPkg, "layer": "tools", "allowed_imports": []any{},
			"owner": "P0-04", "summary": "Mod.",
			"interface": map[string]any{"go": "func F()"},
		}
		if err := sch.Validate(goodPkgDoc); err != nil {
			t.Fatalf("standard Draft 2020-12 schema rejected valid package %q: %v", goodPkg, err)
		}
	}
	if _, err := exec.LookPath("node"); err == nil {
		js := `const re = new RegExp(process.argv[1], "u");
for (const p of ["a","internal/a","_internal/pkg_1","internal/v1.0","internal/sub-pkg"]) if (!re.test(p)) process.exit(2);
for (const p of ["-pkg","-","internal/-sub","internal/-","api.v1/sub","internal/math++","internal/a~b","internal/.hidden","internal/a..b"]) if (re.test(p)) process.exit(3);`
		if out, err := exec.CommandContext(t.Context(), "node", "-e", js, pkgPathRE.String()).CombinedOutput(); err != nil {
			t.Fatalf("ECMA-262 node parity check failed: %v\n%s", err, out)
		}
	}
}

func TestContractNegativeSpaceAndReviewCases(t *testing.T) {
	base := "contract: demo.test\nkind: data\nversion: 1\nstatus: draft\nowner: P0-04\nsummary: Demo.\ndata:\n  - {name: id, type: string, required: true}\n"
	dir := t.TempDir()

	// Exact scalar version cases (integral decimal, precision beyond float64, MaxInt boundary, octal).
	for _, vc := range []struct {
		name string
		raw  string
		want int
	}{
		{"integral_decimal", "1.0", 1},
		{"beyond_float64", "9007199254740993.0", 9007199254740993},
		{"max_int", "9223372036854775807", math.MaxInt},
		{"octal", "010", 8},
	} {
		p := filepath.Join(dir, "v_"+vc.name+".yaml")
		if err := os.WriteFile(p, []byte(strings.Replace(base, "version: 1", "version: "+vc.raw, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := contract.Load(p)
		if err != nil || c.Version != vc.want || c.Fields["version"] != vc.want {
			t.Fatalf("version %s Load = (%+v, %v), want Version and Fields[version] == %d", vc.raw, c, err, vc.want)
		}
	}

	aliasPath := filepath.Join(dir, "v_alias.yaml")
	aliasYAML := "contract: demo.alias\nkind: function\nstatus: draft\npackage: internal/demo\nowner: P0-04\nsummary: Alias.\ninterface:\n  go: func A()\nfunctions:\n  - name: A\n    examples:\n      - {given: {v: &rev 1}, then: {}}\nversion: *rev\n"
	if err := os.WriteFile(aliasPath, []byte(aliasYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := contract.Load(aliasPath); err != nil || c.Version != 1 || c.Fields["version"] != 1 {
		t.Fatalf("alias version Load = (%+v, %v), want Version=1", c, err)
	}

	nestedMergePath := filepath.Join(dir, "v_nested_merge.yaml")
	nestedMergeYAML := "contract: demo.merge\nkind: function\nstatus: draft\npackage: internal/demo\nowner: P0-04\nsummary: Merge.\ninterface:\n  go: func A()\nfunctions:\n  - name: A\n    examples:\n      - given:\n          base: &a {version: 2}\n          mid: &b\n            <<: *a\n            version: 3\n        then: {}\n<<: *b\n"
	if err := os.WriteFile(nestedMergePath, []byte(nestedMergeYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := contract.Load(nestedMergePath); err != nil || c.Version != 3 || c.Fields["version"] != 3 {
		t.Fatalf("nested merge version Load = (%+v, %v), want Version=3", c, err)
	}

	twoFnPath := filepath.Join(dir, "twofn.yaml")
	twoFnYAML := "contract: demo.two\nkind: function\nversion: 1\nstatus: draft\npackage: internal/demo\nowner: P0-04\nsummary: Two.\ninterface:\n  go: |\n    func A()\n    func B()\nfunctions:\n  - name: A\n    examples:\n      - {given: {}, then: {}}\n  - name: B\n"
	if err := os.WriteFile(twoFnPath, []byte(twoFnYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := contract.Load(twoFnPath); err != nil {
		t.Fatalf("two-function with one example failed: %v", err)
	}

	vecFnPath := filepath.Join(dir, "vecfn.yaml")
	vecFnYAML := "contract: demo.vec\nkind: function\nversion: 1\nstatus: draft\npackage: internal/demo\nowner: P0-04\nsummary: Vec.\nvectors: [testdata/vectors/v1.json#fn]\ninterface:\n  go: func A()\nfunctions:\n  - name: A\n"
	if err := os.WriteFile(vecFnPath, []byte(vecFnYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := contract.Load(vecFnPath); err != nil {
		t.Fatalf("vector-backed function with listed function without examples failed: %v", err)
	}

	tests := []struct {
		name    string
		yaml    string
		wantKey string
	}{
		{"empty", "", ""},
		{"list_root", "- a\n- b\n", ""},
		{"trailing_doc", base + "---\ncontract: demo.extra\n", ""},
		{"duplicate_key", base + "owner: P0-05\n", ""},
		{"non_string_key", base + "errors:\n  1: bad\n", "errors"},
		{"blank_owner", strings.Replace(base, "owner: P0-04", "owner: \"   \"", 1), "owner"},
		{"date_owner", strings.Replace(base, "owner: P0-04", "owner: 2026-12-06", 1), "owner"},
		{"date_allowed_import", "contract: demo.mod\nkind: module\nversion: 1\nstatus: draft\npackage: internal/demo\nlayer: tools\nallowed_imports: [2026-12-06]\nowner: P0-04\nsummary: Demo.\ninterface:\n  go: func F()\n", "allowed_imports[0]"},
		{"rounding_fractional_version", strings.Replace(base, "version: 1", "version: 1.00000000000000001", 1), "version"},
		{"overflow_version", strings.Replace(base, "version: 1", "version: 9223372036854775808", 1), "version"},
		{"zero_version", strings.Replace(base, "version: 1", "version: 0", 1), "version"},
		{"float_version", strings.Replace(base, "version: 1", "version: 1.5", 1), "version"},
		{"undotted_id", strings.Replace(base, "demo.test", "billing", 1), "contract"},
		{"double_dot_id", strings.Replace(base, "demo.test", "billing..ApplyCredit.", 1), "contract"},
		{"unknown_key", base + "extra_key: 1\n", "extra_key"},
		{"camel_error_map", base + "errors:\n  badCode: nope\n", "errors.badCode"},
		{"empty_data", strings.Replace(base, "  - {name: id, type: string, required: true}\n", "  []\n", 1), "data"},
		{"named_data_bad_required", "contract: demo.mod\nkind: module\nversion: 1\nstatus: draft\npackage: internal/demo\nlayer: tools\nallowed_imports: []\nowner: P0-04\nsummary: Demo.\ninterface:\n  go: func F()\ndata:\n  Item:\n    - {name: id, type: string, required: \"yes\"}\n", "data.Item[0].required"},
		{"vector_example_bad_type", "contract: demo.fn\nkind: function\nversion: 1\nstatus: draft\npackage: internal/demo\nowner: P0-04\nsummary: Fn.\ninterface:\n  go: func F()\nfunctions:\n  - name: F\n    examples:\n      - {vector: 3}\n", "functions[0].examples[0].vector"},
		{"given_example_missing_then", "contract: demo.fn\nkind: function\nversion: 1\nstatus: draft\npackage: internal/demo\nowner: P0-04\nsummary: Fn.\ninterface:\n  go: func F()\nfunctions:\n  - name: F\n    examples:\n      - {given: {}}\n", "functions[0].examples[0].then"},
		{"blank_request_string", "contract: api.x\nkind: endpoint\nversion: 1\nstatus: draft\nowner: P0-04\nsummary: Demo.\nrequest: \"  \"\nresponses: {}\n", "request"},
		{"two_fn_no_examples", strings.Replace(twoFnYAML, "    examples:\n      - {given: {}, then: {}}\n", "", 1), ""},
		{"endpoint_missing_responses", "contract: api.x\nkind: endpoint\nversion: 1\nstatus: draft\nowner: P0-04\nsummary: Demo.\nrequest: {}\n", "responses"},
		{"ui_missing_states", "contract: ui.x\nkind: ui\nversion: 1\nstatus: draft\nowner: P0-04\nsummary: Demo.\n", "states"},
		{"nested_dup_endpoint", "contract: api.x\nkind: endpoint\nversion: 1\nstatus: draft\nowner: P0-04\nsummary: Demo.\nrequest:\n  invoice:\n    total: 1\n    total: 2\nresponses: {}\n", "request.invoice.total"},
		{"nested_dup_example", "contract: demo.fn\nkind: function\nversion: 1\nstatus: draft\npackage: internal/demo\nowner: P0-04\nsummary: Fn.\ninterface:\n  go: func F()\nfunctions:\n  - name: F\n    examples:\n      - {given: {a: 1, a: 2}, then: {}}\n", "functions[0].examples[0].given.a"},
		{"module_fn_missing_examples", "contract: demo.mod\nkind: module\nversion: 1\nstatus: draft\npackage: internal/demo\nlayer: tools\nallowed_imports: []\nowner: P0-04\nsummary: Mod.\ninterface:\n  go: func F()\nfunctions:\n  - name: F\n", "functions[0].examples"},
		{"nbsp_vector", "contract: demo.fn\nkind: function\nversion: 1\nstatus: draft\npackage: internal/demo\nowner: P0-04\nsummary: Fn.\nvectors: [\"\u00a0\"]\ninterface:\n  go: func F()\n", "vectors[0]"},
		{"em_space_vector", "contract: demo.fn\nkind: function\nversion: 1\nstatus: draft\npackage: internal/demo\nowner: P0-04\nsummary: Fn.\nvectors: [\"\u2003\"]\ninterface:\n  go: func F()\n", "vectors[0]"},
		{"nan_in_example", "contract: demo.fn\nkind: function\nversion: 1\nstatus: draft\npackage: internal/demo\nowner: P0-04\nsummary: Fn.\ninterface:\n  go: func F()\nfunctions:\n  - name: F\n    examples:\n      - {given: {x: .nan}, then: {}}\n", "functions[0].examples[0].given.x"},
		{"cyclic_alias", "contract: demo.fn\nkind: function\nversion: 1\nstatus: draft\npackage: internal/demo\nowner: P0-04\nsummary: Fn.\ninterface:\n  go: func F()\nfunctions:\n  - name: F\n    examples:\n      - {given: &cyc [*cyc], then: {}}\n", "functions[0].examples[0].given[0]"},
		{"cyclic_mapping_alias", "contract: demo.fn\nkind: function\nversion: 1\nstatus: draft\npackage: internal/demo\nowner: P0-04\nsummary: Fn.\ninterface:\n  go: func F()\nfunctions:\n  - name: F\n    examples:\n      - {given: &cyc {a: *cyc}, then: {}}\n", "functions[0].examples[0].given.a"},
		{"explicit_int_tag_version", strings.Replace(base, "version: 1", "version: !!int foo", 1), "version"},
		{"explicit_int_tag_float_version", strings.Replace(base, "version: 1", "version: !!int 1.0", 1), "version"},
		{"explicit_bool_tag_nested", "contract: demo.fn\nkind: function\nversion: 1\nstatus: draft\npackage: internal/demo\nowner: P0-04\nsummary: Fn.\ninterface:\n  go: func F()\nfunctions:\n  - name: F\n    examples:\n      - {given: {x: !!bool maybe}, then: {}}\n", "functions[0].examples[0].given.x"},
		{"invalid_binary_tag", strings.Replace(base, "summary: Demo.", "summary: !!binary notbase64!", 1), "summary"},
		{"invalid_merge_scalar", "contract: api.x\nkind: endpoint\nversion: 1\nstatus: draft\nowner: P0-04\nsummary: Demo.\nrequest:\n  <<: 123\nresponses: {}\n", "request"},
		{"invalid_merge_alias_to_seq", "contract: api.x\nkind: endpoint\nversion: 1\nstatus: draft\nowner: P0-04\nsummary: Demo.\nrequest:\n  items: &s [{a: 1}]\n  <<: *s\nresponses: {}\n", "request"},
		{"pkg_trailing_space", "contract: demo.mod\nkind: module\nversion: 1\nstatus: draft\npackage: \"internal/source \"\nlayer: tools\nallowed_imports: []\nowner: P0-04\nsummary: Mod.\ninterface:\n  go: func F()\n", "package"},
		{"pkg_leading_space", "contract: demo.mod\nkind: module\nversion: 1\nstatus: draft\npackage: \" internal/source\"\nlayer: tools\nallowed_imports: []\nowner: P0-04\nsummary: Mod.\ninterface:\n  go: func F()\n", "package"},
		{"pkg_embedded_space", "contract: demo.mod\nkind: module\nversion: 1\nstatus: draft\npackage: \"internal /source\"\nlayer: tools\nallowed_imports: []\nowner: P0-04\nsummary: Mod.\ninterface:\n  go: func F()\n", "package"},
		{"pkg_dot_dot", "contract: demo.mod\nkind: module\nversion: 1\nstatus: draft\npackage: \"../source\"\nlayer: tools\nallowed_imports: []\nowner: P0-04\nsummary: Mod.\ninterface:\n  go: func F()\n", "package"},
		{"pkg_dot_slash", "contract: demo.mod\nkind: module\nversion: 1\nstatus: draft\npackage: \"./source\"\nlayer: tools\nallowed_imports: []\nowner: P0-04\nsummary: Mod.\ninterface:\n  go: func F()\n", "package"},
		{"pkg_inner_dot_dot", "contract: demo.mod\nkind: module\nversion: 1\nstatus: draft\npackage: \"internal/../source\"\nlayer: tools\nallowed_imports: []\nowner: P0-04\nsummary: Mod.\ninterface:\n  go: func F()\n", "package"},
		{"pkg_domain_prefix", "contract: demo.mod\nkind: module\nversion: 1\nstatus: draft\npackage: \"github.com/example/pkg\"\nlayer: tools\nallowed_imports: []\nowner: P0-04\nsummary: Mod.\ninterface:\n  go: func F()\n", "package"},
		{"pkg_first_seg_dot", "contract: demo.mod\nkind: module\nversion: 1\nstatus: draft\npackage: \"api.v1/sub\"\nlayer: tools\nallowed_imports: []\nowner: P0-04\nsummary: Mod.\ninterface:\n  go: func F()\n", "package"},
		{"pkg_leading_dash_root", "contract: demo.mod\nkind: module\nversion: 1\nstatus: draft\npackage: \"-pkg\"\nlayer: tools\nallowed_imports: []\nowner: P0-04\nsummary: Mod.\ninterface:\n  go: func F()\n", "package"},
		{"pkg_leading_dash_segment", "contract: demo.mod\nkind: module\nversion: 1\nstatus: draft\npackage: \"internal/-sub\"\nlayer: tools\nallowed_imports: []\nowner: P0-04\nsummary: Mod.\ninterface:\n  go: func F()\n", "package"},
		{"pkg_dash_only_segment", "contract: demo.mod\nkind: module\nversion: 1\nstatus: draft\npackage: \"internal/-\"\nlayer: tools\nallowed_imports: []\nowner: P0-04\nsummary: Mod.\ninterface:\n  go: func F()\n", "package"},
		{"pkg_plus", "contract: demo.mod\nkind: module\nversion: 1\nstatus: draft\npackage: \"internal/math++\"\nlayer: tools\nallowed_imports: []\nowner: P0-04\nsummary: Mod.\ninterface:\n  go: func F()\n", "package"},
		{"pkg_tilde", "contract: demo.mod\nkind: module\nversion: 1\nstatus: draft\npackage: \"internal/a~b\"\nlayer: tools\nallowed_imports: []\nowner: P0-04\nsummary: Mod.\ninterface:\n  go: func F()\n", "package"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := filepath.Join(dir, tt.name+".yaml")
			if err := os.WriteFile(p, []byte(tt.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := contract.Load(p)
			var cerr *contract.Error
			if !errors.As(err, &cerr) {
				t.Fatalf("Load(%s) err = %T (%v), want *contract.Error", tt.name, err, err)
			}
			if cerr.Error() == "" {
				t.Fatal("Error() returned empty string")
			}
			if tt.wantKey != "" && cerr.Key != tt.wantKey {
				t.Fatalf("Load(%s) Key = %q, want %q (err: %v)", tt.name, cerr.Key, tt.wantKey, cerr)
			}
		})
	}
}

func TestDepguardParityWithGolangciLint(t *testing.T) {
	if _, err := exec.LookPath("golangci-lint"); err != nil {
		t.Skip("golangci-lint not installed")
	}
	cases := []struct {
		name        string
		golangciYML string
		allowedImp  string
		goImport    string
		wantExit    int
		wantWarn    bool
	}{
		{
			name: "default_rules_when_depguard_enabled_empty",
			golangciYML: `version: "2"
linters:
  default: none
  enable: [depguard]
`,
			allowedImp: "internal/target",
			goImport:   "example.com/demo/internal/target",
			wantExit:   1,
		},
		{
			name: "recursive_glob_does_not_match_direct_file",
			golangciYML: `version: "2"
linters:
  default: none
  enable: [depguard]
  settings:
    depguard:
      rules:
        subonly:
          list-mode: strict
          files: ["${config-path}/internal/source/**/*.go"]
          allow: [$gostd]
`,
			allowedImp: "internal/target",
			goImport:   "example.com/demo/internal/target",
			wantExit:   0,
			wantWarn:   false,
		},
		{
			name: "overlapping_rules_intersection_allowed_no_false_warn",
			golangciYML: `version: "2"
linters:
  default: none
  enable: [depguard]
  settings:
    depguard:
      rules:
        r1:
          list-mode: strict
          files: ["${config-path}/internal/source/*.go"]
          allow: [$gostd, example.com/demo/internal/target$, example.com/demo/internal/other$]
        r2:
          list-mode: strict
          files: ["${config-path}/internal/source/doc.go"]
          allow: [$gostd, example.com/demo/internal/target$]
`,
			allowedImp: "internal/target",
			goImport:   "example.com/demo/internal/target",
			wantExit:   0,
			wantWarn:   false,
		},
		{
			name: "overlapping_rules_second_forbids",
			golangciYML: `version: "2"
linters:
  default: none
  enable: [depguard]
  settings:
    depguard:
      rules:
        r1:
          list-mode: strict
          files: ["${config-path}/internal/source/*.go"]
          allow: [$gostd, example.com/demo/internal/target$]
        r2:
          list-mode: strict
          files: ["${config-path}/internal/source/doc.go"]
          allow: [$gostd]
`,
			allowedImp: "internal/target",
			goImport:   "example.com/demo/internal/target",
			wantExit:   1,
		},
		{
			name: "specific_file_and_deny_struct_forbidden",
			golangciYML: `version: "2"
linters:
  default: none
  enable: [depguard]
  settings:
    depguard:
      rules:
        src:
          list-mode: strict
          files: ["${config-path}/internal/source/doc.go"]
          allow: [$gostd]
          deny:
            - pkg: example.com/demo/internal/target
              desc: forbidden target
`,
			allowedImp: "internal/target",
			goImport:   "example.com/demo/internal/target",
			wantExit:   1,
		},
		{
			name: "strict_allow_more_specific_than_deny",
			golangciYML: `version: "2"
linters:
  default: none
  enable: [depguard]
  settings:
    depguard:
      rules:
        src:
          list-mode: strict
          files: ["${config-path}/internal/source/doc.go"]
          allow: [$gostd, example.com/demo/internal/target$]
          deny:
            - pkg: example.com/demo/internal
              desc: deny general
`,
			allowedImp: "internal/target",
			goImport:   "example.com/demo/internal/target",
			wantExit:   0,
			wantWarn:   false,
		},
		{
			name: "strict_equal_deny_overrides_allow_no_false_warn",
			golangciYML: `version: "2"
linters:
  default: none
  enable: [depguard]
  settings:
    depguard:
      rules:
        src:
          list-mode: strict
          files: ["${config-path}/internal/source/doc.go"]
          allow: [$gostd, example.com/demo/internal/target$]
          deny:
            - pkg: example.com/demo/internal/target$
              desc: blocked
`,
			allowedImp: "",
			goImport:   "fmt",
			wantExit:   0,
			wantWarn:   false,
		},
		{
			name: "lax_with_deny_all_internal_no_warn",
			golangciYML: `version: "2"
linters:
  default: none
  enable: [depguard]
  settings:
    depguard:
      rules:
        src:
          list-mode: lax
          files: ["$all", "!$test"]
          allow: [example.com/demo/internal/target$]
          deny:
            - pkg: example.com/demo/internal
              desc: block other internal
`,
			allowedImp: "internal/target",
			goImport:   "example.com/demo/internal/target",
			wantExit:   0,
			wantWarn:   false,
		},
		{
			name: "glob_char_class_matches_doc",
			golangciYML: `version: "2"
linters:
  default: none
  enable: [depguard]
  settings:
    depguard:
      rules:
        src:
          list-mode: strict
          files: ["${config-path}/internal/source/[d]oc.go"]
          allow: [$gostd]
`,
			allowedImp: "internal/target",
			goImport:   "example.com/demo/internal/target",
			wantExit:   1,
		},
		{
			name: "glob_caret_is_literal_in_gobwas",
			golangciYML: `version: "2"
linters:
  default: none
  enable: [depguard]
  settings:
    depguard:
      rules:
        src:
          list-mode: strict
          files: ["${config-path}/internal/source/[^d]oc.go"]
          allow: [$gostd]
`,
			allowedImp: "internal/target",
			goImport:   "example.com/demo/internal/target",
			wantExit:   1,
		},
		{
			name: "glob_brace_alternation_matches_doc",
			golangciYML: `version: "2"
linters:
  default: none
  enable: [depguard]
  settings:
    depguard:
      rules:
        src:
          list-mode: strict
          files: ["${config-path}/internal/source/{other,{do*,nope}}.go"]
          allow: [$gostd]
`,
			allowedImp: "internal/target",
			goImport:   "example.com/demo/internal/target",
			wantExit:   1,
		},
		{
			name: "prefix_allow_with_exact_and_subpkg_deny_still_warns_for_sibling",
			golangciYML: `version: "2"
linters:
  default: none
  enable: [depguard]
  settings:
    depguard:
      rules:
        src:
          list-mode: strict
          files: ["$all", "!$test"]
          allow: [$gostd, example.com/demo/internal/tool]
          deny:
            - pkg: example.com/demo/internal/tool$
              desc: exact
            - pkg: example.com/demo/internal/tool/
              desc: sub
`,
			allowedImp: "",
			goImport:   "fmt",
			wantExit:   0,
			wantWarn:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/demo\n\ngo 1.27\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repo, ".golangci.yml"), []byte(tc.golangciYML), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(repo, "internal", "target"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repo, "internal", "target", "target.go"), []byte("package target\nfunc X() {}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(repo, "internal", "source"), 0o755); err != nil {
				t.Fatal(err)
			}
			srcCode := "package source\nimport _ \"" + tc.goImport + "\"\n"
			if tc.goImport == "example.com/demo/internal/target" {
				srcCode = "package source\nimport \"example.com/demo/internal/target\"\nfunc F() { target.X() }\n"
			}
			if err := os.WriteFile(filepath.Join(repo, "internal", "source", "doc.go"), []byte(srcCode), 0o600); err != nil {
				t.Fatal(err)
			}
			impLine := "allowed_imports: []\n"
			if tc.allowedImp != "" {
				impLine = "allowed_imports: [" + tc.allowedImp + "]\n"
			}
			contractPath := filepath.Join(repo, "source.yaml")
			contractYAML := "contract: demo.source\nkind: module\nversion: 1\nstatus: draft\npackage: internal/source\nlayer: tools\n" + impLine + "owner: P0-04\nsummary: Source.\ninterface:\n  go: func F()\n"
			if err := os.WriteFile(contractPath, []byte(contractYAML), 0o600); err != nil {
				t.Fatal(err)
			}

			lintCmd := exec.CommandContext(t.Context(), "golangci-lint", "run", "--no-config=false")
			lintCmd.Dir = repo
			lintOut, lintErr := lintCmd.CombinedOutput()
			lintExit := 0
			if lintErr != nil {
				lintExit = 1
			}
			if lintExit != tc.wantExit {
				t.Fatalf("golangci-lint exit = %d, want %d\n%s", lintExit, tc.wantExit, lintOut)
			}

			rules, modPath, err := loadDepguard(repo)
			if err != nil {
				t.Fatal(err)
			}
			c, err := contract.Load(contractPath)
			if err != nil {
				t.Fatal(err)
			}
			errs, warns := checkDepguard(repo, contractPath, c, rules, modPath)
			gotExit := 0
			if len(errs) > 0 {
				gotExit = 1
			}
			if gotExit != lintExit {
				t.Fatalf("contractcheck exit = %d, golangci-lint exit = %d (errs=%v, lint=%s)", gotExit, lintExit, errs, lintOut)
			}
			if (len(warns) > 0) != tc.wantWarn {
				t.Fatalf("warns = %v, wantWarn = %v", warns, tc.wantWarn)
			}
		})
	}
}

func TestDepguardProbeRuleMatching(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/demo\n\ngo 1.27\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	yml := `version: "2"
linters:
  default: none
  enable: [depguard]
  settings:
    depguard:
      rules:
        nested_brace:
          list-mode: strict
          files: ["${config-path}/internal/unimpl/{other,{do*,nope}}.go", "!$test"]
          allow: [$gostd]
        neg_list:
          list-mode: strict
          files: ["${config-path}/internal/neglist/[!x]*.go", "!$test"]
          allow: [$gostd]
        excluded_doc:
          list-mode: strict
          files: ["${config-path}/internal/excluded/*.go", "!${config-path}/internal/excluded/doc.go"]
          allow: [$gostd]
        sub_tree:
          list-mode: strict
          files: ["${config-path}/internal/ops/**/*.go", "!$test"]
          allow: [$gostd]
`
	if err := os.WriteFile(filepath.Join(repo, ".golangci.yml"), []byte(yml), 0o600); err != nil {
		t.Fatal(err)
	}
	rules, modPath, err := loadDepguard(repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		pkg     string
		wantErr bool
	}{
		{"internal/unimpl", true},
		{"internal/neglist", true},
		{"internal/ops/work", true},
		{"internal/excluded", false},
	} {
		cp := filepath.Join(repo, filepath.Base(tc.pkg)+".yaml")
		cy := "contract: demo." + filepath.Base(tc.pkg) + "\nkind: module\nversion: 1\nstatus: draft\npackage: " + tc.pkg + "\nlayer: tools\nallowed_imports: [internal/target]\nowner: P0-04\nsummary: Probe.\ninterface:\n  go: func F()\n"
		if err := os.WriteFile(cp, []byte(cy), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := contract.Load(cp)
		if err != nil {
			t.Fatal(err)
		}
		errs, _ := checkDepguard(repo, cp, c, rules, modPath)
		if (len(errs) > 0) != tc.wantErr {
			t.Fatalf("%s errs = %v, wantErr = %v", tc.pkg, errs, tc.wantErr)
		}
	}
}

func TestContractCheckScanBoundary(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/demo\n\ngo 1.27\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"contracts/cli", "contracts/records", "contracts/other"} {
		if err := os.MkdirAll(filepath.Join(repo, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	exitCodes := "success: 0\npending: 3\nrejected: 4\ninvalid_input: 2\nnot_found: 4\nbad_revision: 4\nid_conflict: 4\ninactive_assignment: 4\nunauthenticated: 5\nunavailable: 6\nintegrity_error: 7\nunsupported_version: 7\n"
	exitPath := filepath.Join(repo, "contracts", "cli", "exit-codes.yaml")
	if err := os.WriteFile(exitPath, []byte(exitCodes), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "contracts", "records", "records.draft.yaml"), []byte("not: a contract\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "contracts", "records", "sample.draft.yml"), []byte("not: a contract\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	valid := "contract: demo.data\nkind: data\nversion: 1\nstatus: draft\nowner: P0-04\nsummary: Data.\ndata:\n  - {name: id, type: string, required: true}\n"
	validPath := filepath.Join(repo, "contracts", "other", "valid.yaml")
	if err := os.WriteFile(validPath, []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Chdir(repo)
	var stderr bytes.Buffer
	if code := run(nil, &stderr); code != 0 {
		t.Fatalf("run(nil) with exit-codes.yaml = %d, want 0\n%s", code, stderr.String())
	}
	stderr.Reset()
	if code := run([]string{filepath.Join("contracts", "cli", "exit-codes.yaml")}, &stderr); code != 0 {
		t.Fatalf("explicit relative exit-codes.yaml = %d, want 0\n%s", code, stderr.String())
	}
	stderr.Reset()
	if code := run([]string{exitPath}, &stderr); code != 0 {
		t.Fatalf("explicit abs exit-codes.yaml = %d, want 0\n%s", code, stderr.String())
	}
	// Passing the same file twice must deduplicate rather than report duplicate ID.
	stderr.Reset()
	if code := run([]string{validPath, filepath.Join("contracts", "other", "valid.yaml")}, &stderr); code != 0 {
		t.Fatalf("repeated same file = %d, want 0\n%s", code, stderr.String())
	}

	sub := filepath.Join(repo, "tools", "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Run("subdir_cwd", func(t *testing.T) {
		t.Chdir(sub)
		var subErr bytes.Buffer
		if code := run([]string{filepath.Join("..", "..", "contracts")}, &subErr); code != 0 {
			t.Fatalf("subdir scan = %d, want 0\n%s", code, subErr.String())
		}
	})

	// Unlisted .yml flat map must fail both default scan and direct file arg.
	t.Run("unlisted_yml_rejected", func(t *testing.T) {
		ymlPath := filepath.Join(repo, "contracts", "other", "unknown.yml")
		if err := os.WriteFile(ymlPath, []byte("success: 0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(ymlPath) })
		var e bytes.Buffer
		if code := run(nil, &e); code != 1 {
			t.Fatalf("run(nil) with unknown.yml = %d, want 1\n%s", code, e.String())
		}
		e.Reset()
		if code := run([]string{ymlPath}, &e); code != 1 {
			t.Fatalf("direct unknown.yml = %d, want 1\n%s", code, e.String())
		}
	})

	// Symlink pointing to exit-codes.yaml must NOT inherit the data-file skip.
	t.Run("symlink_to_exit_codes_rejected", func(t *testing.T) {
		link := filepath.Join(repo, "contracts", "other", "unlisted.yaml")
		if err := os.Symlink(filepath.Join("..", "cli", "exit-codes.yaml"), link); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(link) })
		var e bytes.Buffer
		if code := run(nil, &e); code != 1 {
			t.Fatalf("run(nil) with symlinked exit-codes = %d, want 1\n%s", code, e.String())
		}
		e.Reset()
		if code := run([]string{link}, &e); code != 1 {
			t.Fatalf("direct symlinked exit-codes = %d, want 1\n%s", code, e.String())
		}
	})

	// Symlinked directory arg pointing to contracts/cli must NOT skip exit-codes.yaml.
	t.Run("symlink_dir_arg_rejected", func(t *testing.T) {
		dirLink := filepath.Join(repo, "contracts", "otherdir")
		if err := os.Symlink(filepath.Join("..", "contracts", "cli"), dirLink); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(dirLink) })
		var e bytes.Buffer
		if code := run([]string{dirLink}, &e); code != 1 {
			t.Fatalf("run(symlink dir) = %d, want 1\n%s", code, e.String())
		}
	})

	// Nested symlink-to-root inside contracts/ must not spoof repoRel into dataFiles.
	t.Run("symlink_loop_to_root_does_not_spoof", func(t *testing.T) {
		loopLink := filepath.Join(repo, "contracts", "loop")
		if err := os.Symlink(filepath.Join(".."), loopLink); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(loopLink) })
		var e bytes.Buffer
		if code := run([]string{filepath.Join(loopLink, "contracts", "cli", "exit-codes.yaml")}, &e); code != 1 {
			t.Fatalf("spoofed root symlink path = %d, want 1\n%s", code, e.String())
		}
	})

	// Duplicate contract ID across two files must fail and name both files.
	t.Run("duplicate_contract_id_rejected", func(t *testing.T) {
		dup := strings.Replace(valid, "demo.data", "demo.shared", 1)
		aPath := filepath.Join(repo, "contracts", "a.yaml")
		bPath := filepath.Join(repo, "contracts", "b.yaml")
		if err := os.WriteFile(aPath, []byte(dup), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bPath, []byte(dup), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(aPath); _ = os.Remove(bPath) })
		var e bytes.Buffer
		if code := run(nil, &e); code != 1 {
			t.Fatalf("duplicate contract ID = %d, want 1\n%s", code, e.String())
		}
		out := e.String()
		if !strings.Contains(out, "contracts/a.yaml") || !strings.Contains(out, "contracts/b.yaml") || !strings.Contains(out, "demo.shared") {
			t.Fatalf("duplicate ID error must identify both files and ID, got:\n%s", out)
		}
	})

	// Unlisted YAML without contract key must fail, even with the same basename elsewhere.
	if err := os.WriteFile(filepath.Join(repo, "contracts", "other", "exit-codes.yaml"), []byte("success: 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if code := run(nil, &stderr); code != 1 {
		t.Fatalf("unlisted YAML without contract key = %d, want 1\n%s", code, stderr.String())
	}

	// checkDepguard must also reject invalid package paths directly before probing.
	for _, badPkg := range []string{"internal/source ", "../source", "", "-pkg", "internal/-sub", "internal/-", "internal/math++"} {
		errs, _ := checkDepguard(repo, "bad.yaml", &contract.Contract{Fields: map[string]any{"package": badPkg}}, nil, "example.com/demo")
		if len(errs) == 0 {
			t.Fatalf("checkDepguard accepted invalid package %q", badPkg)
		}
	}
}
