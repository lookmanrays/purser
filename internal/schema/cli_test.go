package schema_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lookmanrays/purser/internal/testvectors"
	"gopkg.in/yaml.v3"
)

func cliParity(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "cli", "reference-parity.json"))
	if err != nil {
		t.Fatal(err)
	}
	return decodeObject(t, raw)
}

func cliViolation(t *testing.T, name string, value any, pointer string) {
	t.Helper()
	violation := requireViolation(t, name, value)
	if violation.Schema != name || violation.Pointer != pointer {
		t.Errorf("violation = schema %q, pointer %q; want schema %q, pointer %q",
			violation.Schema, violation.Pointer, name, pointer)
	}
}

func TestAC1_CLIWireReplies(t *testing.T) {
	defer guard(t)
	wire := testvectors.Wire().Expected
	requireValid(t, "cli.init", wire.Init, "expected.init")
	requireValid(t, "cli.status", wire.InitialStatus, "expected.initial_status")
	requireValid(t, "cli.why", wire.WhyActiveCommitment, "expected.why_active_commitment")

	var replay map[string]any
	for _, status := range wire.StatusByRevision {
		requireValid(t, "cli.status", status, fmt.Sprintf("status at revision %v", status["revision"]))
		if status["revision"] == wire.ReplayEqualsStatusAtRevision {
			replay = status
		}
	}
	if replay == nil || replay["as_of"] != wire.ReplayAsOf {
		t.Fatal("wire vector lacks the status object for the specified replay revision and time")
	}
	requireValid(t, "cli.replay", replay, "status at the rebuilt head")
	for i, reply := range wire.AdmissionReplies {
		requireValid(t, "cli.propose", reply["stdout"], fmt.Sprintf("admission reply %d stdout", i))
	}
}

func TestAC1_CLIWireReplyViolations(t *testing.T) {
	defer guard(t)
	wire := testvectors.Wire().Expected
	init := maps.Clone(wire.Init)
	delete(init, "head_hash")
	status := maps.Clone(wire.InitialStatus)
	status["revision"] = fmt.Sprint(status["revision"])
	why := maps.Clone(wire.WhyActiveCommitment)
	reasons := why["reasons"].([]any)
	reason := maps.Clone(reasons[0].(map[string]any))
	reason["refs"] = false
	why["reasons"] = []any{reason}

	for _, test := range []struct {
		name    string
		schema  string
		value   any
		pointer string
	}{
		{"init_missing_head_hash", "cli.init", init, "/head_hash"},
		{"status_string_revision", "cli.status", status, "/revision"},
		{"why_wrong_refs_type", "cli.why", why, "/reasons/0/refs"},
		{"replay_input_as_output", "cli.replay", wire.ReplayAsOf, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			defer guard(t)
			cliViolation(t, test.schema, test.value, test.pointer)
		})
	}

	for _, reply := range wire.AdmissionReplies {
		stdout := reply["stdout"].(map[string]any)
		receipt := stdout["receipt"].(map[string]any)
		if receipt["disposition"] != "pending" {
			continue
		}
		incomplete := maps.Clone(receipt)
		incomplete["details"] = map[string]any{}
		cliViolation(t, "cli.propose", map[string]any{"v": stdout["v"], "receipt": incomplete}, "/receipt/details/approval_id")
		return
	}
	t.Fatal("wire vector lacks a pending receipt")
}

func TestAC2_CLIErrorEnvelopes(t *testing.T) {
	defer guard(t)
	fixture := cliParity(t)
	exits := fixture["error_exits"].(map[string]any)
	for code := range exits {
		t.Run(code, func(t *testing.T) {
			defer guard(t)
			reply := map[string]any{"v": int64(1), "error": map[string]any{"code": code, "details": map[string]any{}}}
			requireValid(t, "cli.error", reply, code)
		})
	}
	for _, group := range []string{"reference_errors", "malformed_proposals"} {
		for name, value := range fixture[group].(map[string]any) {
			t.Run(group+"/"+name, func(t *testing.T) {
				defer guard(t)
				capture := value.(map[string]any)
				stdout := capture["stdout"].(map[string]any)
				code := name
				if group == "malformed_proposals" {
					code = "invalid_input"
				}
				if stdout["error"].(map[string]any)["code"] != code || capture["exit"] != exits[code] {
					t.Fatalf("reference fixture %q has the wrong error or exit for %q: %v", name, code, capture)
				}
				requireValid(t, "cli.error", stdout, name)
			})
		}
	}
}

func TestAC2_CLIErrorViolations(t *testing.T) {
	defer guard(t)
	fixture := cliParity(t)
	ref := fixture["reference_errors"].(map[string]any)["not_found"].(map[string]any)
	base := ref["stdout"].(map[string]any)
	for _, test := range []struct {
		name   string
		key    string
		value  any
		remove bool
	}{
		{name: "unrecognized_code", key: "code", value: "unrecognized_error"},
		{name: "details_array", key: "details", value: []any{}},
		{name: "missing_details", key: "details", remove: true},
		{name: "unknown_key", key: "unexpected", value: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			defer guard(t)
			reply := maps.Clone(base)
			nested := maps.Clone(reply["error"].(map[string]any))
			if test.remove {
				delete(nested, test.key)
			} else {
				nested[test.key] = test.value
			}
			reply["error"] = nested
			cliViolation(t, "cli.error", reply, "/error/"+test.key)
		})
	}
}

func TestAC3_DesignToolContract(t *testing.T) {
	defer guard(t)
	design, err := os.ReadFile(filepath.Join("..", "..", "docs", "design.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, tools, ok := strings.Cut(string(design), "## Tools and code generation\n")
	if !ok {
		t.Fatal("design lacks the Tools and code generation section")
	}
	intro, _, _ := strings.Cut(tools, "\n## ")
	_, example, ok := strings.Cut(intro, "```yaml\n")
	if !ok {
		t.Fatal("Tools and code generation lacks a YAML example")
	}
	example, _, ok = strings.Cut(example, "\n```")
	if !ok {
		t.Fatal("tool-contract example lacks a closing fence")
	}
	var value map[string]any
	if err := yaml.Unmarshal([]byte(example), &value); err != nil {
		t.Fatal(err)
	}
	cost := value["cost"].(map[string]any)
	// YAML's default integer type is int. Validate expects codec-compatible integers.
	cost["tokens"] = int64(cost["tokens"].(int))
	requireValid(t, "tool-contract", value, "design tool contract")

	missingEffects := maps.Clone(value)
	delete(missingEffects, "effects")
	cliViolation(t, "tool-contract", missingEffects, "/effects")
}

func TestAC4_CLIExitCodeMap(t *testing.T) {
	defer guard(t)
	fixture := cliParity(t)
	expected := make(map[string]int64)
	for _, group := range []string{"error_exits", "domain_exits"} {
		for code, status := range fixture[group].(map[string]any) {
			expected[code] = status.(int64)
		}
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "cli", "exit-codes.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	var actual map[string]int64
	if err := decoder.Decode(&actual); err != nil {
		t.Fatal(err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		t.Fatalf("expected one exit-code map, got another YAML document or parse error: %v", err)
	}
	if !maps.Equal(actual, expected) {
		t.Errorf("exit-code map = %v; want %v", actual, expected)
	}
}

func TestAC5_CLIFrontierAndContext(t *testing.T) {
	defer guard(t)
	replies := cliParity(t)["replies"].(map[string]any)
	requireValid(t, "cli.frontier", replies["frontier"], "reference frontier stdout")
	requireValid(t, "cli.context", replies["context"], "reference context stdout")
}

func TestAC5_CLIFrontierAndContextViolations(t *testing.T) {
	defer guard(t)
	replies := cliParity(t)["replies"].(map[string]any)
	t.Run("frontier_missing_subject", func(t *testing.T) {
		defer guard(t)
		frontier := maps.Clone(replies["frontier"].(map[string]any))
		actions := frontier["actions"].([]any)
		action := maps.Clone(actions[0].(map[string]any))
		delete(action, "subject")
		frontier["actions"] = []any{action}
		cliViolation(t, "cli.frontier", frontier, "/actions/0/subject")
	})

	context := replies["context"].(map[string]any)
	for _, test := range []struct {
		name    string
		pointer string
		alter   func(map[string]any)
	}{
		{"missing_capabilities", "/capabilities", func(reply map[string]any) { delete(reply, "capabilities") }},
		{"empty_effects", "/effects", func(reply map[string]any) { reply["effects"] = []any{} }},
		{"empty_work_supports", "/work_supports", func(reply map[string]any) { reply["work_supports"] = map[string]any{} }},
		{"unknown_key", "/unexpected~1~0", func(reply map[string]any) { reply["unexpected/~"] = true }},
	} {
		t.Run(test.name, func(t *testing.T) {
			defer guard(t)
			altered := maps.Clone(context)
			test.alter(altered)
			cliViolation(t, "cli.context", altered, test.pointer)
		})
	}
}
