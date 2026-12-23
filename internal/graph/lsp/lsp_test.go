package lsp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/graph/lsp"
)

type scenario struct {
	Name        string
	Path        string
	Line        int
	Col         int
	IncludeDecl bool
	Query       string
	NewName     string
	Sessions    [][]exchange
	Want        json.RawMessage
	Error       *lsp.Error
}

type fixtureClient struct {
	client  *lsp.Client
	ctx     context.Context
	root    string
	logPath string
	sources map[string]string
	closed  bool
}

func guard(t *testing.T) {
	if value := recover(); value != nil {
		t.Fatalf("panic: %v", value)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func decodeFixture[T any](t *testing.T, data []byte) T {
	t.Helper()
	// The fixture fields are typed; wire params and results remain raw JSON.
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func scenarios(t *testing.T, name string) []scenario {
	t.Helper()
	path := filepath.Join("testdata", "exchanges", name+".json")
	suite := decodeFixture[struct{ Cases []scenario }](t, readFile(t, path))
	if len(suite.Cases) == 0 {
		t.Fatalf("no fixture cases in %s", path)
	}
	return suite.Cases
}

func scenarioNamed(t *testing.T, suite, name string) scenario {
	t.Helper()
	for _, fixture := range scenarios(t, suite) {
		if fixture.Name == name {
			return fixture
		}
	}
	t.Fatalf("fixture %q missing from %s", name, suite)
	return scenario{}
}

func writeFile(t *testing.T, path string, contents []byte) {
	t.Helper()
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatal(err)
	}
}

func newFixtureClient(t *testing.T, fixture scenario, timeout time.Duration) *fixtureClient {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "project space")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	sources := decodeFixture[map[string]string](t, readFile(t, "testdata/sources.json"))
	for path, content := range sources {
		writeFile(t, filepath.Join(root, path), []byte(content))
	}
	script, err := json.Marshal(fixture.Sessions)
	if err != nil {
		t.Fatal(err)
	}
	uri := (&url.URL{Scheme: "file", Path: filepath.ToSlash(root)}).String()
	scriptPath := filepath.Join(dir, "server-script.json")
	writeFile(t, scriptPath, bytes.ReplaceAll(script, []byte("file:///workspace"), []byte(uri)))

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	h := &fixtureClient{ctx: ctx, root: root, sources: sources, logPath: filepath.Join(dir, "server.log")}
	t.Cleanup(func() {
		defer guard(t)
		// Each acceptance test can make its own assertions about Close.
		if h.client != nil && !h.closed {
			_ = h.client.Close()
		}
		for _, line := range h.events(t) {
			if strings.HasPrefix(line, "problem ") {
				t.Errorf("fixture server %s", line)
			}
		}
	})
	h.client, err = lsp.Start(ctx, lsp.Config{
		Command: []string{executable, fixtureServerArg, scriptPath, h.logPath},
		Root:    root, Timeout: timeout,
	})
	if err != nil {
		t.Fatal(err)
	}
	if h.client == nil {
		t.Fatal("Start returned a nil client")
	}
	return h
}

func (h *fixtureClient) events(t *testing.T) []string {
	t.Helper()
	log, err := os.ReadFile(h.logPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(log)), "\n")
}

func (h *fixtureClient) starts(t *testing.T) []int {
	t.Helper()
	var pids []int
	for _, event := range h.events(t) {
		if pid, ok := strings.CutPrefix(event, "start "); ok {
			n, err := strconv.Atoi(pid)
			if err != nil {
				t.Fatal(err)
			}
			pids = append(pids, n)
		}
	}
	return pids
}

func (h *fixtureClient) references(fixture scenario) ([]lsp.Location, error) {
	return h.client.References(h.ctx, filepath.Join(h.root, fixture.Path), fixture.Line, fixture.Col, fixture.IncludeDecl)
}

func assertClientError(t *testing.T, err error, want *lsp.Error) {
	t.Helper()
	var got *lsp.Error
	if !errors.As(err, &got) || got == nil {
		t.Fatalf("error type = %T, want *lsp.Error with code %q", err, want.Code)
	}
	if got.Code != want.Code || got.RPCCode != want.RPCCode {
		t.Fatalf("error codes = (%q, %d), want (%q, %d)", got.Code, got.RPCCode, want.Code, want.RPCCode)
	}
	if got.Message == "" {
		t.Fatalf("empty description for %q", got.Code)
	}
	if want.Message != "" && got.Message != want.Message {
		t.Fatalf("RPC error message = %q, want %q", got.Message, want.Message)
	}
}

func relativePath(t *testing.T, root, path string) string {
	t.Helper()
	if !filepath.IsAbs(path) {
		return filepath.ToSlash(filepath.Clean(path))
	}
	relative, err := filepath.Rel(root, path)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.ToSlash(relative)
}

func assertSet[T comparable](t *testing.T, got, want []T) {
	t.Helper()
	remaining := slices.Clone(got)
	for _, item := range want {
		index := slices.Index(remaining, item)
		if index < 0 {
			t.Fatalf("got %+v, missing %+v from expected %+v", got, item, want)
		}
		remaining = slices.Delete(remaining, index, index+1)
	}
	if len(remaining) != 0 {
		t.Fatalf("unexpected results %+v, want %+v", remaining, want)
	}
}

func assertLocations(t *testing.T, root string, got []lsp.Location, want json.RawMessage) {
	t.Helper()
	for index := range got {
		got[index].Path = relativePath(t, root, got[index].Path)
	}
	assertSet(t, got, decodeFixture[[]lsp.Location](t, want))
}

const fixtureTimeout = 3 * time.Second

func TestAC1_DefinitionExchange(t *testing.T) {
	defer guard(t)
	for _, fixture := range scenarios(t, "definition") {
		t.Run(fixture.Name, func(t *testing.T) {
			defer guard(t)
			h := newFixtureClient(t, fixture, fixtureTimeout)
			got, err := h.client.Definition(h.ctx, filepath.Join(h.root, fixture.Path), fixture.Line, fixture.Col)
			if err != nil {
				t.Fatal(err)
			}
			assertLocations(t, h.root, got, fixture.Want)
		})
	}
}

func TestAC1_ReferencesExchange(t *testing.T) {
	defer guard(t)
	fixture := scenarioNamed(t, "references", "with_declaration")
	h := newFixtureClient(t, fixture, fixtureTimeout)
	got, err := h.references(fixture)
	if err != nil {
		t.Fatal(err)
	}
	assertLocations(t, h.root, got, fixture.Want)
}

func TestAC1_HoverExchanges(t *testing.T) {
	defer guard(t)
	for _, fixture := range scenarios(t, "hover") {
		t.Run(fixture.Name, func(t *testing.T) {
			defer guard(t)
			h := newFixtureClient(t, fixture, fixtureTimeout)
			got, err := h.client.Hover(h.ctx, filepath.Join(h.root, fixture.Path), fixture.Line, fixture.Col)
			if err != nil {
				t.Fatal(err)
			}
			if want := decodeFixture[string](t, fixture.Want); got != want {
				t.Fatalf("hover = %q, want %q", got, want)
			}
		})
	}
}

func TestAC1_WorkspaceSymbolsExchange(t *testing.T) {
	defer guard(t)
	fixture := scenarioNamed(t, "symbols", "mapped_kinds")
	h := newFixtureClient(t, fixture, fixtureTimeout)
	got, err := h.client.WorkspaceSymbols(h.ctx, fixture.Query)
	if err != nil {
		t.Fatal(err)
	}
	for index := range got {
		got[index].Location.Path = relativePath(t, h.root, got[index].Location.Path)
	}
	assertSet(t, got, decodeFixture[[]lsp.Symbol](t, fixture.Want))
}

func TestAC1_SymbolKindMapping(t *testing.T) {
	defer guard(t)
	fixture := decodeFixture[struct{ Kinds map[int]string }](t, readFile(t, "testdata/symbol_kinds.json"))
	if len(fixture.Kinds) == 0 {
		t.Fatal("missing symbol kind fixture")
	}
	var numbers []int
	for kind := range fixture.Kinds {
		numbers = append(numbers, kind)
	}
	slices.Sort(numbers)
	for _, kind := range numbers {
		t.Run(strconv.Itoa(kind), func(t *testing.T) {
			defer guard(t)
			if got, want := lsp.SymbolKind(kind), fixture.Kinds[kind]; got != want {
				t.Fatalf("symbol kind %d = %q, want %q", kind, got, want)
			}
		})
	}
}

func TestAC1_JSONRPCErrorDetails(t *testing.T) {
	defer guard(t)
	fixture := scenarioNamed(t, "lifecycle", "rpc_error")
	h := newFixtureClient(t, fixture, fixtureTimeout)
	_, err := h.references(fixture)
	assertClientError(t, err, fixture.Error)
	got, err := h.references(fixture)
	if err != nil {
		t.Fatal(err)
	}
	assertLocations(t, h.root, got, fixture.Want)
}

func TestAC2_UTF16ByteColumns(t *testing.T) {
	defer guard(t)
	// The server checks the outbound UTF-16 position before replaying the
	// inbound range. The line contains both a BMP and a supplementary rune.
	fixture := scenarioNamed(t, "references", "utf16")
	h := newFixtureClient(t, fixture, fixtureTimeout)
	got, err := h.references(fixture)
	if err != nil {
		t.Fatal(err)
	}
	assertLocations(t, h.root, got, fixture.Want)
}

func TestAC3_RenamePreviewsWithoutWriting(t *testing.T) {
	defer guard(t)
	for _, fixture := range scenarios(t, "rename") {
		t.Run(fixture.Name, func(t *testing.T) {
			defer guard(t)
			h := newFixtureClient(t, fixture, fixtureTimeout)
			before := make(map[string]time.Time)
			for path := range h.sources {
				info, err := os.Stat(filepath.Join(h.root, path))
				if err != nil {
					t.Fatal(err)
				}
				before[path] = info.ModTime()
			}
			got, err := h.client.Rename(h.ctx, filepath.Join(h.root, fixture.Path), fixture.Line, fixture.Col, fixture.NewName)
			if fixture.Error != nil {
				assertClientError(t, err, fixture.Error)
			} else if err != nil {
				t.Fatal(err)
			}
			for index := range got {
				got[index].Path = relativePath(t, h.root, got[index].Path)
			}
			assertSet(t, got, decodeFixture[[]lsp.Edit](t, fixture.Want))
			entries, err := os.ReadDir(h.root)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != len(h.sources) {
				t.Fatalf("rename changed workspace entries: %v", entries)
			}
			for path, source := range h.sources {
				absolute := filepath.Join(h.root, path)
				if data := readFile(t, absolute); string(data) != source {
					t.Errorf("rename changed %s to %q", path, data)
				}
				info, err := os.Stat(absolute)
				if err != nil {
					t.Fatal(err)
				}
				if !info.ModTime().Equal(before[path]) {
					t.Errorf("rename modified %s", path)
				}
			}
		})
	}
}

func TestAC4_CrashRestartsOnce(t *testing.T) {
	defer guard(t)
	for _, name := range []string{"restart_success", "restart_limit"} {
		t.Run(name, func(t *testing.T) {
			defer guard(t)
			fixture := scenarioNamed(t, "lifecycle", name)
			h := newFixtureClient(t, fixture, fixtureTimeout)
			got, err := h.references(fixture)
			if fixture.Error != nil {
				assertClientError(t, err, fixture.Error)
			} else {
				if err != nil {
					t.Fatal(err)
				}
				assertLocations(t, h.root, got, fixture.Want)
			}
			if starts := h.starts(t); len(starts) != 2 || starts[0] == starts[1] {
				t.Fatalf("server PIDs = %v, want an initial server and one replacement", starts)
			}
		})
	}
}

func TestAC5_TimeoutLeavesClientUsable(t *testing.T) {
	defer guard(t)
	fixture := scenarioNamed(t, "lifecycle", "timeout")
	const timeout = 750 * time.Millisecond
	h := newFixtureClient(t, fixture, timeout)
	started := time.Now()
	_, err := h.references(fixture)
	elapsed := time.Since(started)
	assertClientError(t, err, fixture.Error)
	if elapsed < timeout || elapsed > 4*timeout {
		t.Fatalf("call took %s with Config.Timeout %s", elapsed, timeout)
	}
	got, err := h.references(fixture)
	if err != nil {
		t.Fatal(err)
	}
	assertLocations(t, h.root, got, fixture.Want)
}

func TestAC6_CloseShutsDownAndExits(t *testing.T) {
	defer guard(t)
	fixture := scenarioNamed(t, "lifecycle", "close")
	h := newFixtureClient(t, fixture, fixtureTimeout)
	if got := h.starts(t); len(got) != 0 {
		t.Fatalf("server started before first request: %v", got)
	}
	got, err := h.client.WorkspaceSymbols(h.ctx, fixture.Query)
	if err != nil {
		t.Fatal(err)
	}
	assertSet(t, got, decodeFixture[[]lsp.Symbol](t, fixture.Want))
	pids := h.starts(t)
	if len(pids) != 1 {
		t.Fatalf("server PIDs = %v, want one", pids)
	}

	deadline := time.Now().Add(2 * time.Second)
	h.closed = true
	closed := make(chan error, 1)
	go func() {
		defer func() {
			if value := recover(); value != nil {
				closed <- fmt.Errorf("panic: %v", value)
			}
		}()
		closed <- h.client.Close()
	}()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Until(deadline)):
		t.Fatal("Close did not return within two seconds")
	}
	for {
		err := syscall.Kill(pids[0], 0)
		if time.Now().After(deadline) {
			t.Fatal("server did not shut down within two seconds of Close")
		}
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if err != nil {
			t.Fatalf("checking whether server exited: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if events := h.events(t); len(events) != 2 || events[1] != "exit" {
		t.Fatalf("server lifecycle = %v, want a start and a clean exit after shutdown", events)
	}
}
