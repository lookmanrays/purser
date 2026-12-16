package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"
)

func guard(t *testing.T) {
	t.Helper()
	if r := recover(); r != nil {
		t.Fatalf("panic: %v", r)
	}
}

var allRoles = []Role{
	"router",
	"architect",
	"lead",
	"test_author",
	"implementer",
	"integrator",
	"reviewer",
}

type fakeClock struct {
	mu  sync.Mutex
	cur time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{cur: start}
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cur
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cur = c.cur.Add(d)
}

type sleepRecorder struct {
	mu      sync.Mutex
	sleeps  []time.Duration
	clock   *fakeClock
	onSleep func(ctx context.Context, d time.Duration) error
}

func (s *sleepRecorder) sleep(ctx context.Context, d time.Duration) error {
	s.mu.Lock()
	s.sleeps = append(s.sleeps, d)
	clk := s.clock
	hook := s.onSleep
	s.mu.Unlock()
	if hook != nil {
		return hook(ctx, d)
	}
	if clk != nil {
		clk.advance(d)
	}
	return ctx.Err()
}

func (s *sleepRecorder) recorded() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]time.Duration, len(s.sleeps))
	copy(out, s.sleeps)
	return out
}

type scriptedStep struct {
	reply   Reply
	err     error
	advance time.Duration
}

type recordedCall struct {
	model string
	req   Request
}

type fakeProvider struct {
	mu          sync.Mutex
	steps       []scriptedStep
	calls       []recordedCall
	healthErr   error
	healthCalls int
	clock       *fakeClock
}

func (p *fakeProvider) Complete(_ context.Context, model string, r Request) (Reply, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	copied := r
	if r.Messages != nil {
		copied.Messages = append([]Message(nil), r.Messages...)
	}
	if r.Schema != nil {
		copied.Schema = append([]byte(nil), r.Schema...)
	}
	p.calls = append(p.calls, recordedCall{model: model, req: copied})

	idx := len(p.calls) - 1
	if idx >= len(p.steps) {
		return Reply{}, &Error{Code: "provider_unavailable", Detail: "no scripted reply"}
	}
	step := p.steps[idx]
	if p.clock != nil && step.advance > 0 {
		p.clock.advance(step.advance)
	}
	return step.reply, step.err
}

func (p *fakeProvider) Health(_ context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.healthCalls++
	return p.healthErr
}

func (p *fakeProvider) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.calls)
}

func (p *fakeProvider) callAt(i int) recordedCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[i]
}

func (p *fakeProvider) healthCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.healthCalls
}

func requireErrorCode(t *testing.T, err error, wantCode string) *Error {
	t.Helper()
	if err == nil {
		t.Fatalf("got nil error, want *Error with code %q", wantCode)
	}
	var me *Error
	if !errors.As(err, &me) {
		t.Fatalf("got error %T (%v), want *Error with code %q", err, err, wantCode)
	}
	if me.Code != wantCode {
		t.Fatalf("got Error.Code = %q (detail=%q), want %q", me.Code, me.Detail, wantCode)
	}
	return me
}

func assertErrorCode(t *testing.T, err error, wantCode string) {
	t.Helper()
	_ = requireErrorCode(t, err, wantCode)
}

func writeTempYAML(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "models.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp yaml: %v", err)
	}
	return p
}

func singleModelConfig(prices Prices) Config {
	return Config{
		Providers: map[string]ProviderConfig{
			"fakeprov": {
				Kind:      "fake",
				BaseURL:   "http://localhost:11434/v1",
				APIKeyEnv: "TEST_PURSER_API_KEY",
			},
		},
		Models: map[string]Spec{
			"fast": {
				Provider: "fakeprov",
				Name:     "fake-model-v1",
				Prices:   prices,
			},
		},
		Roles: map[Role]map[Tier]string{
			"implementer": {
				"local": "fast",
			},
		},
	}
}

func simpleRequest() Request {
	return Request{
		Role:        "implementer",
		Tier:        "local",
		Messages:    []Message{{Role: "user", Content: "hello"}},
		MaxTokens:   64,
		Temperature: 0,
	}
}

type refReplayMsg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type refReplayReq struct {
	Provider     string         `json:"provider"`
	Model        string         `json:"model"`
	StablePrefix string         `json:"stable_prefix"`
	System       string         `json:"system"`
	Messages     []refReplayMsg `json:"messages"`
	Schema       string         `json:"schema"`
	MaxTokens    int            `json:"max_tokens"`
	Temperature  string         `json:"temperature"`
}

type refRecordReply struct {
	Text             string `json:"text"`
	InputTokens      int64  `json:"input_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
	CachedTokens     int64  `json:"cached_tokens"`
	OutputTokens     int64  `json:"output_tokens"`
}

type refRecordFile struct {
	Key      string         `json:"key"`
	Provider string         `json:"provider"`
	Model    string         `json:"model"`
	Request  refReplayReq   `json:"request"`
	Reply    refRecordReply `json:"reply"`
}

func refReplayKeyInput(t *testing.T, provider, model string, r Request) refReplayReq {
	t.Helper()
	msgs := make([]refReplayMsg, len(r.Messages))
	for i, m := range r.Messages {
		msgs[i] = refReplayMsg(m)
	}
	schemaStr := ""
	if len(r.Schema) > 0 {
		var buf bytes.Buffer
		if err := json.Compact(&buf, r.Schema); err != nil {
			t.Fatalf("compact schema: %v", err)
		}
		schemaStr = buf.String()
	}
	return refReplayReq{
		Provider:     provider,
		Model:        model,
		StablePrefix: r.StablePrefix,
		System:       r.System,
		Messages:     msgs,
		Schema:       schemaStr,
		MaxTokens:    r.MaxTokens,
		Temperature:  strconv.FormatFloat(r.Temperature, 'g', -1, 64),
	}
}

func expectedReplayKey(t *testing.T, provider, model string, r Request) string {
	t.Helper()
	in := refReplayKeyInput(t, provider, model, r)
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal replay key input: %v", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func assertExactObjectKeys(t *testing.T, label string, obj map[string]any, want []string) {
	t.Helper()
	got := make([]string, 0, len(obj))
	for k := range obj {
		got = append(got, k)
	}
	sort.Strings(got)
	wantSorted := append([]string(nil), want...)
	sort.Strings(wantSorted)
	if !reflect.DeepEqual(got, wantSorted) {
		t.Fatalf("%s JSON keys = %v, want exact keys %v", label, got, wantSorted)
	}
}

func decodeStrictJSONTree(t *testing.T, raw []byte) any {
	t.Helper()
	var tree any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&tree); err != nil {
		t.Fatalf("decode record JSON: %v", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		t.Fatalf("unexpected trailing JSON after record object: err=%v val=%v", err, trailing)
	}
	return tree
}

func assertRecordFileExact(t *testing.T, raw []byte, want refRecordFile) {
	t.Helper()

	gotTree := decodeStrictJSONTree(t, raw)
	top, ok := gotTree.(map[string]any)
	if !ok {
		t.Fatalf("record root is %T, want JSON object", gotTree)
	}

	assertExactObjectKeys(t, "record", top, []string{"key", "provider", "model", "request", "reply"})

	reqObj, ok := top["request"].(map[string]any)
	if !ok {
		t.Fatalf("record.request is %T, want JSON object", top["request"])
	}
	assertExactObjectKeys(t, "record.request", reqObj, []string{
		"provider", "model", "stable_prefix", "system",
		"messages", "schema", "max_tokens", "temperature",
	})

	msgs, ok := reqObj["messages"].([]any)
	if !ok {
		t.Fatalf("record.request.messages is %T, want JSON array", reqObj["messages"])
	}
	for i, item := range msgs {
		msgObj, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("record.request.messages[%d] is %T, want JSON object", i, item)
		}
		assertExactObjectKeys(t, "record.request.messages[]", msgObj, []string{"role", "content"})
	}

	replyObj, ok := top["reply"].(map[string]any)
	if !ok {
		t.Fatalf("record.reply is %T, want JSON object", top["reply"])
	}
	assertExactObjectKeys(t, "record.reply", replyObj, []string{
		"text", "input_tokens", "cache_write_tokens", "cached_tokens", "output_tokens",
	})

	wantRaw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal expected record file: %v", err)
	}
	wantTree := decodeStrictJSONTree(t, wantRaw)
	if !reflect.DeepEqual(gotTree, wantTree) {
		t.Fatalf("record JSON tree mismatch:\ngot:  %#v\nwant: %#v", gotTree, wantTree)
	}
}

func writeRawReplayRecord(t *testing.T, dir, provider, model string, req Request, replyJSON string) string {
	t.Helper()
	in := refReplayKeyInput(t, provider, model, req)
	key := expectedReplayKey(t, provider, model, req)
	rec := struct {
		Key      string          `json:"key"`
		Provider string          `json:"provider"`
		Model    string          `json:"model"`
		Request  refReplayReq    `json:"request"`
		Reply    json.RawMessage `json:"reply"`
	}{
		Key:      key,
		Provider: provider,
		Model:    model,
		Request:  in,
		Reply:    json.RawMessage(replyJSON),
	}
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		t.Fatalf("marshal raw replay record: %v", err)
	}
	p := filepath.Join(dir, key+".json")
	if err := os.WriteFile(p, append(raw, '\n'), 0o600); err != nil {
		t.Fatalf("write raw replay record %s: %v", p, err)
	}
	return key
}

func assertJSONInt(t *testing.T, got any, want int64) {
	t.Helper()
	switch v := got.(type) {
	case float64:
		if v != float64(want) {
			t.Fatalf("got JSON number %v, want %d", v, want)
		}
	case json.Number:
		n, err := v.Int64()
		if err != nil || n != want {
			t.Fatalf("got json.Number %q (err=%v), want %d", v, err, want)
		}
	case int64:
		if v != want {
			t.Fatalf("got int64 %d, want %d", v, want)
		}
	case int:
		if int64(v) != want {
			t.Fatalf("got int %d, want %d", v, want)
		}
	default:
		t.Fatalf("got JSON value %T (%v), want integer %d", got, got, want)
	}
}

func seqJitter(vals ...float64) func() float64 {
	var mu sync.Mutex
	idx := 0
	return func() float64 {
		mu.Lock()
		defer mu.Unlock()
		if idx >= len(vals) {
			return vals[len(vals)-1]
		}
		v := vals[idx]
		idx++
		return v
	}
}
