package openai_test

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lookmanrays/purser/internal/model"
	"github.com/lookmanrays/purser/internal/model/openai"
)

const (
	providerName = "local"
	modelName    = "qwen2.5-coder"
	keyEnv       = "PURSER_TEST_OPENAI_KEY"
	cachedReply  = `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":120,"prompt_tokens_details":{"cached_tokens":100},"completion_tokens":30}}`
)

func guard(t *testing.T) {
	t.Helper()
	if r := recover(); r != nil {
		t.Fatalf("panic: %v", r)
	}
}

func request() model.Request {
	return model.Request{
		Role: "implementer", Tier: "local", WorkID: "record-test",
		Messages: []model.Message{
			{Role: "user", Content: "hello"},
			{Role: "assistant", Content: "hi"},
			{Role: "user", Content: "continue"},
		},
		MaxTokens: 64,
	}
}

func newProvider(t *testing.T, url string) model.Provider {
	t.Helper()
	p, err := openai.New(providerName, model.ProviderConfig{Kind: "openai", BaseURL: url})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return p
}

func requireCode(t *testing.T, err error, code string) string {
	t.Helper()
	var got *model.Error
	if !errors.As(err, &got) || got == nil || got.Code != code {
		t.Fatalf("error = %v, want *model.Error with code %q", err, code)
	}
	return got.Detail
}

func writeReply(t *testing.T, w http.ResponseWriter, status int, body string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if body != "" {
		if _, err := io.WriteString(w, body); err != nil {
			t.Errorf("writing fixture response: %v", err)
		}
	}
}

func assertJSON(t *testing.T, body []byte, want string) {
	t.Helper()
	gotValue, wantValue := jsontext.Value(body), jsontext.Value(want)
	if err := gotValue.Canonicalize(); err != nil {
		t.Fatalf("invalid request JSON %q: %v", body, err)
	}
	if err := wantValue.Canonicalize(); err != nil {
		t.Fatalf("invalid expected JSON %q: %v", want, err)
	}
	if !bytes.Equal(gotValue, wantValue) {
		t.Errorf("request JSON = %s\nwant %s", gotValue, wantValue)
	}
}

func TestAC1_CompletionWireShapeAndKeyRotation(t *testing.T) {
	defer guard(t)

	const schema = `{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"],"additionalProperties":false}`
	const messages = `{"role":"user","content":"hello"},{"role":"assistant","content":"hi"},{"role":"user","content":"continue"}`
	const responseFormat = `,"response_format":{"type":"json_schema","json_schema":{"name":"purser_output","schema":` + schema + `,"strict":true}}`
	const firstKey, rotatedKey = "fixture-first-key", "fixture-rotated-key"

	type exchange struct {
		method, uri, mediaType string
		auth                   []string
		body                   []byte
		readErr                error
	}
	requests := make(chan exchange, 1)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, err := io.ReadAll(r.Body)
		mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		select {
		case requests <- exchange{r.Method, r.URL.RequestURI(), mediaType, r.Header.Values("Authorization"), body, err}:
		default:
			t.Error("received an unexpected additional HTTP request")
		}
		writeReply(t, w, http.StatusOK, cachedReply)
	}))
	t.Cleanup(srv.Close)

	// Register restoration before constructing the provider and before any os.Unsetenv.
	t.Setenv(keyEnv, "")
	cfg := model.ProviderConfig{Kind: "openai", BaseURL: srv.URL + "/v1", APIKeyEnv: keyEnv}
	p, err := openai.New(providerName, cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cfg.APIKeyEnv = ""
	noEnv, err := openai.NewWithClient(providerName, cfg, nil)
	if err != nil {
		t.Fatalf("NewWithClient with nil client: %v", err)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("constructors made %d HTTP requests", got)
	}

	cases := []struct {
		name, prefix, system, wantSystem string
		env, format                      string
		temperature                      float64
		unset, noEnvConfig               bool
	}{
		{name: "unset_key_and_no_system", unset: true},
		{name: "set_after_construction_and_schema", prefix: "Stable\n", system: "variable", wantSystem: "Stable\nvariable", env: firstKey, format: responseFormat, temperature: 0.25},
		{name: "rotated_key_and_prefix_only", prefix: "Stable\n", wantSystem: "Stable\n", env: rotatedKey},
		{name: "empty_key_and_system_only", system: "variable", wantSystem: "variable"},
		{name: "no_key_variable_configured", env: firstKey, noEnvConfig: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			t.Setenv(keyEnv, tc.env)
			if tc.unset {
				if err := os.Unsetenv(keyEnv); err != nil {
					t.Fatal(err)
				}
			}
			r := request()
			r.StablePrefix, r.System, r.Temperature = tc.prefix, tc.system, tc.temperature
			if tc.format != "" {
				r.Schema = []byte(schema)
			}
			provider := p
			if tc.noEnvConfig {
				provider = noEnv
			}
			if _, err := provider.Complete(t.Context(), modelName, r); err != nil {
				t.Fatalf("Complete: %v", err)
			}
			var got exchange
			select {
			case got = <-requests:
			default:
				t.Fatal("Complete sent no HTTP request")
			}
			if got.readErr != nil {
				t.Fatal(got.readErr)
			}
			if got.method != http.MethodPost || got.uri != "/v1/chat/completions" || got.mediaType != "application/json" {
				t.Errorf("request = %s %s with Content-Type %q, want POST /v1/chat/completions with application/json", got.method, got.uri, got.mediaType)
			}
			var wantAuth []string
			if tc.env != "" && !tc.noEnvConfig {
				wantAuth = []string{"Bearer " + tc.env}
			}
			if !reflect.DeepEqual(got.auth, wantAuth) {
				t.Errorf("Authorization = %q, want %q", got.auth, wantAuth)
			}
			wantMessages := messages
			if tc.wantSystem != "" {
				wantMessages = fmt.Sprintf(`{"role":"system","content":%q},`, tc.wantSystem) + messages
			}
			want := fmt.Sprintf(`{"model":%q,"messages":[%s],"max_tokens":64,"temperature":%g%s}`, modelName, wantMessages, tc.temperature, tc.format)
			assertJSON(t, got.body, want)
		})
	}
	if got := calls.Load(); got != int32(len(cases)) {
		t.Errorf("HTTP request count = %d, want %d", got, len(cases))
	}
}

func TestAC2_CompletionContentAndUsage(t *testing.T) {
	defer guard(t)

	// The cached counts come from the example in contracts/model/openai.yaml.
	cases := []struct {
		name, body, code string
		status           int
		want             model.Reply
	}{
		{name: "cached_and_first_choice", status: http.StatusCreated,
			body: `{"choices":[{"message":{"content":"ok"}},{"message":{"content":"second"}}],"usage":{"prompt_tokens":120,"prompt_tokens_details":{"cached_tokens":100},"completion_tokens":30}}`,
			want: model.Reply{Text: "ok", InputTokens: 20, CachedTokens: 100, OutputTokens: 30}},
		{name: "absent_cached_count", body: `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":120,"prompt_tokens_details":{},"completion_tokens":30}}`,
			want: model.Reply{Text: "ok", InputTokens: 120, OutputTokens: 30}},
		{name: "explicit_zero_counts", body: `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":0,"completion_tokens":0}}`, want: model.Reply{Text: "ok"}},
		{name: "no_content_in_first_choice", body: `{"choices":[{"message":{"content":null}},{"message":{"content":"second"}}],"usage":{"prompt_tokens":120,"completion_tokens":30}}`, code: "bad_reply"},
		{name: "empty_content", body: `{"choices":[{"message":{"content":""}}],"usage":{"prompt_tokens":120,"completion_tokens":30}}`, code: "bad_reply"},
		{name: "missing_usage", body: `{"choices":[{"message":{"content":"ok"}}]}`, code: "bad_reply"},
		{name: "null_usage", body: `{"choices":[{"message":{"content":"ok"}}],"usage":null}`, code: "bad_reply"},
		{name: "missing_prompt_count", body: `{"choices":[{"message":{"content":"ok"}}],"usage":{"completion_tokens":30}}`, code: "bad_reply"},
		{name: "missing_completion_count", body: `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":120}}`, code: "bad_reply"},
		{name: "no_body", status: http.StatusNoContent, code: "bad_reply"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			status := tc.status
			if status == 0 {
				status = http.StatusOK
			}
			checkReply(t, modelName, status, tc.body, tc.code, tc.want)
		})
	}
}

func TestAC2_ReferenceResponseParity(t *testing.T) {
	defer guard(t)

	var fixture struct {
		Model string
		Cases []struct {
			Name, Body, Code string
			Reply            struct {
				Text   string
				Input  int64 `json:"input_tokens"`
				Output int64 `json:"output_tokens"`
			}
		}
	}
	raw, err := os.ReadFile("testdata/reference_replies.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			defer guard(t)
			want := model.Reply{Text: tc.Reply.Text, InputTokens: tc.Reply.Input, OutputTokens: tc.Reply.Output}
			checkReply(t, fixture.Model, http.StatusOK, tc.Body, tc.Code, want)
		})
	}
}

func checkReply(t *testing.T, name string, status int, body, code string, want model.Reply) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeReply(t, w, status, body)
	}))
	t.Cleanup(srv.Close)
	p := newProvider(t, srv.URL+"/v1")
	got, err := p.Complete(t.Context(), name, request())
	if code != "" {
		requireCode(t, err, code)
		return
	}
	if err != nil || got != want {
		t.Fatalf("Complete = %+v, %v, want %+v", got, err, want)
	}
}

func dropConnection(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		t.Errorf("hijack test connection: %v", err)
		return
	}
	if err := conn.Close(); err != nil {
		t.Errorf("close hijacked connection: %v", err)
	}
}

func TestAC3_CompletionHTTPAndTransportErrors(t *testing.T) {
	defer guard(t)

	for _, tc := range []struct {
		status int
		code   string
	}{
		{http.StatusTooManyRequests, "throttled"},
		{http.StatusInternalServerError, "provider_unavailable"},
		{http.StatusServiceUnavailable, "provider_unavailable"},
		{http.StatusBadRequest, "bad_request"},
		{http.StatusUnauthorized, "bad_request"},
		{http.StatusFound, "bad_request"},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			defer guard(t)
			body := " " + strings.Repeat("é", 300) + " discarded"
			if tc.status == http.StatusFound {
				body = "test redirect reply"
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeReply(t, w, tc.status, body)
			}))
			t.Cleanup(srv.Close)
			p := newProvider(t, srv.URL+"/v1")
			_, err := p.Complete(t.Context(), modelName, request())
			if got, want := requireCode(t, err, tc.code), body[:min(len(body), 512)]; got != want {
				t.Errorf("Detail = %q, want %q", got, want)
			}
		})
	}

	t.Run("dropped_connection", func(t *testing.T) {
		defer guard(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			dropConnection(t, w)
		}))
		t.Cleanup(srv.Close)
		p := newProvider(t, srv.URL+"/v1")
		_, err := p.Complete(t.Context(), modelName, request())
		requireCode(t, err, "provider_unavailable")
	})

	t.Run("timeout_waiting_for_server", func(t *testing.T) {
		defer guard(t)
		var reached atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reached.Store(true)
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
				writeReply(t, w, http.StatusOK, cachedReply)
			}
		}))
		t.Cleanup(srv.Close)
		client := srv.Client()
		client.Timeout = 250 * time.Millisecond
		p, err := openai.NewWithClient(providerName, model.ProviderConfig{Kind: "openai", BaseURL: srv.URL + "/v1"}, client)
		if err != nil {
			t.Fatalf("NewWithClient: %v", err)
		}
		_, err = p.Complete(t.Context(), modelName, request())
		requireCode(t, err, "provider_unavailable")
		if !reached.Load() {
			t.Error("timeout fixture did not receive the request")
		}
	})
}

func TestAC4_HealthAndBaseURL(t *testing.T) {
	defer guard(t)

	for _, tc := range []struct{ name, url string }{
		{"bare_host_and_port", "localhost:11434"},
		{"relative_path", "/v1"},
		{"without_host", "https:///v1"},
		{"other_scheme", "file://localhost/v1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer guard(t)
			_, err := openai.New(providerName, model.ProviderConfig{Kind: "openai", BaseURL: tc.url})
			requireCode(t, err, "config_invalid")
		})
	}

	for _, status := range []int{http.StatusOK, http.StatusNoContent, http.StatusNotModified, http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			defer guard(t)
			var calls atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodGet || r.URL.RequestURI() != "/v1/models" {
					t.Errorf("health request = %s %s, want GET /v1/models", r.Method, r.URL.RequestURI())
				}
				w.WriteHeader(status)
			}))
			t.Cleanup(srv.Close)
			p, err := openai.NewWithClient(providerName, model.ProviderConfig{Kind: "openai", BaseURL: srv.URL + "/v1"}, srv.Client())
			if err != nil {
				t.Fatalf("NewWithClient: %v", err)
			}
			err = p.Health(t.Context())
			if status >= 200 && status < 300 {
				if err != nil {
					t.Fatalf("Health: %v", err)
				}
			} else {
				requireCode(t, err, "provider_unavailable")
			}
			if got := calls.Load(); got != 1 {
				t.Errorf("health HTTP request count = %d, want 1", got)
			}
		})
	}

	t.Run("dropped_connection", func(t *testing.T) {
		defer guard(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			dropConnection(t, w)
		}))
		t.Cleanup(srv.Close)
		p := newProvider(t, srv.URL+"/v1")
		requireCode(t, p.Health(t.Context()), "provider_unavailable")
	})
}

func TestAC5_GatewayRecordsAndReplaysWithoutKey(t *testing.T) {
	defer guard(t)

	const key = "fixture-record-key"
	t.Setenv(keyEnv, key)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+key {
			t.Error("recording did not make the expected authenticated completion request")
		}
		writeReply(t, w, http.StatusOK, cachedReply)
	}))
	t.Cleanup(srv.Close)

	req := request()
	cfg := model.Config{
		Providers: map[string]model.ProviderConfig{providerName: {Kind: "openai", BaseURL: srv.URL + "/v1", APIKeyEnv: keyEnv}},
		Models: map[string]model.Spec{"coder": {Provider: providerName, Name: modelName,
			Prices: model.Prices{Input: 3000000, Output: 15000000}}},
		Roles: map[model.Role]map[model.Tier]string{req.Role: {req.Tier: "coder"}},
	}
	now := func() time.Time { return time.Unix(0, 0) }
	dir := t.TempDir()
	recording, err := model.New(cfg, map[string]model.Factory{"openai": openai.New}, model.Options{RecordDir: dir, Now: now})
	if err != nil {
		t.Fatalf("New record gateway: %v", err)
	}
	got, err := recording.Complete(t.Context(), req)
	if err != nil {
		t.Fatalf("record Complete: %v", err)
	}
	want := model.Response{Text: "ok", Usage: model.Usage{
		Provider: providerName, Model: modelName, InputTokens: 20, CachedTokens: 100,
		OutputTokens: 30, USDMicros: 20*3 + 30*15, Calls: 1,
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("record response = %+v, want %+v", got, want)
	}

	filename := model.ReplayKey(providerName, modelName, req) + ".json"
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filename {
		t.Fatalf("record directory = %v, want only %s", entries, filename)
	}
	raw, err := os.ReadFile(filepath.Join(dir, filename))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(key)) {
		t.Fatal("record contains the API key")
	}

	srv.Close()
	t.Setenv(keyEnv, "")
	replaying, err := model.New(cfg, map[string]model.Factory{"openai": func(string, model.ProviderConfig) (model.Provider, error) {
		t.Fatal("replay tried to build a provider")
		return nil, nil
	}}, model.Options{ReplayDir: dir, Now: now})
	if err != nil {
		t.Fatalf("New replay gateway: %v", err)
	}
	replayed, err := replaying.Complete(t.Context(), req)
	if err != nil || !reflect.DeepEqual(replayed, got) {
		t.Fatalf("replay Complete = %+v, %v, want %+v", replayed, err, got)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("HTTP request count after replay = %d, want 1", got)
	}
}
