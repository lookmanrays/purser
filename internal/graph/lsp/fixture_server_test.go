package lsp_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/kernel/codec"
)

const fixtureServerArg = "--p204-fixture-server"

// Re-encoding a script must preserve absent fields and explicit null replies.
type exchange struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
	Action string          `json:"action,omitempty"`
}

type fixtureRequest struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type fixtureResponse struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == fixtureServerArg {
		os.Exit(runFixtureServer(os.Args[2], os.Args[3]))
	}
	os.Exit(m.Run())
}

// TestFixtureServerScriptRoundTrip exercises the script encoding and server
// subprocess without calling the client stubs.
func TestFixtureServerScriptRoundTrip(t *testing.T) {
	defer guard(t)
	sessions := decodeFixture[[][]exchange](t, []byte(`[[
		{"method":"textDocument/didOpen","params":{"textDocument":{"uri":"file:///workspace/main.go"}}},
		{"method":"textDocument/hover","result":null},
		{"method":"textDocument/references","error":{"code":-32603,"message":"fixture RPC failure"}},
		{"method":"textDocument/references","action":"silence"},
		{"method":"textDocument/references","action":"crash"}
	]]`))
	script, err := json.Marshal(sessions)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "server-script.json")
	logPath := filepath.Join(dir, "server.log")
	writeFile(t, scriptPath, script)

	var input strings.Builder
	for _, payload := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}`,
		`{"jsonrpc":"2.0","method":"initialized","params":{}}`,
		`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":"file:///workspace/main.go","languageId":"go","version":1,"text":"package main"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"textDocument/hover"}`,
		`{"jsonrpc":"2.0","id":3,"method":"textDocument/references"}`,
		`{"jsonrpc":"2.0","id":4,"method":"textDocument/references"}`,
		`{"jsonrpc":"2.0","id":5,"method":"textDocument/references"}`,
	} {
		fmt.Fprintf(&input, "Content-Length: %d\r\n\r\n%s", len(payload), payload)
	}

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, fixtureServerArg, scriptPath, logPath)
	cmd.Stdin = strings.NewReader(input.String())
	output, err := cmd.Output()
	var status *exec.ExitError
	if !errors.As(err, &status) {
		t.Fatalf("fixture process error = %v, want scripted crash", err)
	}
	if status.ExitCode() != 17 {
		t.Fatalf("fixture process error = %v: %s", err, status.Stderr)
	}

	reader := bufio.NewReader(bytes.NewReader(output))
	readResponse := func(id string) fixtureResponse {
		t.Helper()
		payload, err := readFrame(reader)
		if err != nil {
			t.Fatal(err)
		}
		reply := decodeFixture[fixtureResponse](t, payload)
		if reply.Version != "2.0" || string(reply.ID) != id {
			t.Fatalf("unexpected response for request %s: %s", id, payload)
		}
		return reply
	}
	if reply := readResponse("1"); reply.Result == nil || reply.Error != nil {
		t.Fatalf("initialize envelope has result %s and error %s", reply.Result, reply.Error)
	}
	if reply := readResponse("2"); string(reply.Result) != "null" || reply.Error != nil {
		t.Fatalf("explicit null reply has result %s and error %s", reply.Result, reply.Error)
	}
	if reply := readResponse("3"); reply.Result != nil || string(reply.Error) != `{"code":-32603,"message":"fixture RPC failure"}` {
		t.Fatalf("RPC error reply has result %s and error %s", reply.Result, reply.Error)
	}
	if _, err := reader.Peek(1); !errors.Is(err, io.EOF) {
		t.Fatalf("unexpected output after the scripted silence and crash: %v", err)
	}
}

func runFixtureServer(scriptPath, logPath string) int {
	if err := serveFixture(scriptPath, logPath); err != nil {
		if errors.Is(err, errScriptedCrash) {
			return 17
		}
		if logErr := logEvent(logPath, "problem "+err.Error()); logErr != nil {
			fmt.Fprintln(os.Stderr, logErr)
		}
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

var errScriptedCrash = errors.New("scripted server crash")

func serveFixture(scriptPath, logPath string) error {
	script, err := os.ReadFile(scriptPath)
	if err != nil {
		return err
	}
	var sessions [][]exchange
	if err := json.Unmarshal(script, &sessions); err != nil {
		return err
	}
	log, err := os.ReadFile(logPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	session := 0
	for _, line := range strings.Split(string(log), "\n") {
		if strings.HasPrefix(line, "start ") {
			session++
		}
	}
	if err := logEvent(logPath, "start "+strconv.Itoa(os.Getpid())); err != nil {
		return err
	}
	if session >= len(sessions) {
		return fmt.Errorf("unexpected server start %d, scripted %d", session+1, len(sessions))
	}

	init := exchange{Method: "initialize", Result: json.RawMessage(`{"capabilities":{"positionEncoding":"utf-16","textDocumentSync":1,"definitionProvider":true,"referencesProvider":true,"hoverProvider":true,"workspaceSymbolProvider":true,"renameProvider":{"prepareProvider":true}}}`)}
	steps := append([]exchange{init, {Method: "initialized"}}, sessions[session]...)
	steps = append(steps, exchange{Method: "shutdown", Result: json.RawMessage("null")}, exchange{Method: "exit"})
	input := bufio.NewReader(os.Stdin)
	for _, step := range steps {
		if err := replayExchange(input, os.Stdout, step); err != nil {
			return fmt.Errorf("%s: %w", step.Method, err)
		}
	}
	return logEvent(logPath, "exit")
}

func logEvent(path, event string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, event)
	return errors.Join(err, f.Close())
}

func replayExchange(input *bufio.Reader, output io.Writer, step exchange) error {
	for {
		payload, err := readFrame(input)
		if err != nil {
			return err
		}
		var req fixtureRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return err
		}
		if req.Version != "2.0" {
			return fmt.Errorf("invalid JSON-RPC version %q", req.Version)
		}
		hasID := len(req.ID) > 0 && !bytes.Equal(req.ID, []byte("null"))
		if req.Method == "$/cancelRequest" && !hasID {
			continue
		}
		if req.Method != step.Method {
			return fmt.Errorf("got method %q", req.Method)
		}
		wantsID := step.Result != nil || step.Error != nil || step.Action != ""
		if hasID != wantsID {
			return fmt.Errorf("id %s, expected request=%t", req.ID, wantsID)
		}
		if err := checkParams(req.Params, step.Params); err != nil {
			return err
		}
		switch step.Action {
		case "crash":
			return errScriptedCrash
		case "silence":
			return nil
		case "":
			if !hasID {
				return nil
			}
			return writeFrame(output, fixtureResponse{
				Version: "2.0", ID: req.ID, Result: step.Result, Error: step.Error,
			})
		default:
			return fmt.Errorf("unknown fixture action %q", step.Action)
		}
	}
}

func checkParams(got, want json.RawMessage) error {
	if len(want) == 0 {
		return nil
	}
	wantFields, err := codec.DecodeObject(want)
	if err != nil {
		return err
	}
	gotFields, err := codec.DecodeObject(got)
	if err != nil {
		return err
	}
	return checkFields(gotFields, wantFields)
}

func checkFields(got, want map[string]any) error {
	for key, value := range want {
		if nested, ok := value.(map[string]any); ok {
			gotNested, _ := got[key].(map[string]any)
			if err := checkFields(gotNested, nested); err != nil {
				return fmt.Errorf("%s.%w", key, err)
			}
			continue
		}
		gotJSON, err := codec.Encode(got[key])
		if err != nil {
			return err
		}
		wantJSON, err := codec.Encode(value)
		if err != nil {
			return err
		}
		if !bytes.Equal(gotJSON, wantJSON) {
			return fmt.Errorf("%s = %s, want %s", key, gotJSON, wantJSON)
		}
	}
	return nil
}

func readFrame(input *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := input.ReadString('\n')
		if err != nil {
			return nil, err
		}
		if line == "\r\n" {
			break
		}
		header, ok := strings.CutSuffix(line, "\r\n")
		if !ok {
			return nil, fmt.Errorf("invalid header line %q", line)
		}
		key, value, ok := strings.Cut(header, ":")
		if !ok {
			return nil, fmt.Errorf("invalid header %q", header)
		}
		if strings.EqualFold(key, "Content-Length") {
			length, err = strconv.Atoi(strings.TrimSpace(value))
			if err != nil {
				return nil, err
			}
		}
	}
	if length < 0 || length > 1<<20 {
		return nil, fmt.Errorf("invalid frame length %d", length)
	}
	payload := make([]byte, length)
	_, err := io.ReadFull(input, payload)
	return payload, err
}

func writeFrame(output io.Writer, response fixtureResponse) error {
	payload, err := json.Marshal(response)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(output, "Content-Length: %d\r\n\r\n%s", len(payload), payload)
	return err
}
