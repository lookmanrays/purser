// Package openai supplies the gateway's OpenAI-compatible chat completions provider.
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"

	"github.com/lookmanrays/purser/internal/model"
)

type provider struct {
	name      string
	baseURL   *url.URL
	apiKeyEnv string
	client    *http.Client
}

// New builds the gateway's OpenAI-compatible provider using the default HTTP client.
func New(name string, p model.ProviderConfig) (model.Provider, error) {
	return NewWithClient(name, p, nil)
}

// NewWithClient builds the provider using client; a nil client takes http.DefaultClient's
// Transport, Jar and Timeout and leaves the caller's client untouched.
func NewWithClient(name string, p model.ProviderConfig, client *http.Client) (model.Provider, error) {
	u, err := url.Parse(p.BaseURL)
	if err != nil || !u.IsAbs() || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, &model.Error{Code: "config_invalid", Detail: "BaseURL must be an absolute http or https URL: " + p.BaseURL}
	}
	src := client
	if src == nil {
		src = http.DefaultClient
	}
	rt := src.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	c := &http.Client{
		Transport:     stripLocation{rt: rt},
		Jar:           src.Jar,
		Timeout:       src.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &provider{name, u, p.APIKeyEnv, c}, nil
}

// stripLocation drops the Location header from 3xx replies so Client.Do never
// attempts to parse or follow it; the raw response is classified by status.
type stripLocation struct{ rt http.RoundTripper }

func (s stripLocation) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := s.rt.RoundTrip(req)
	if err == nil && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		resp.Header.Del("Location")
	}
	return resp, err
}

func (p *provider) endpoint(seg string) string { return p.baseURL.JoinPath(seg).String() }

type wireMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type wireSchema struct {
	Name   string          `json:"name"`
	Schema json.RawMessage `json:"schema"`
	Strict bool            `json:"strict"`
}

type wireResponseFormat struct {
	Type       string     `json:"type"`
	JSONSchema wireSchema `json:"json_schema"`
}

type wireRequest struct {
	Model          string              `json:"model"`
	Messages       []wireMessage       `json:"messages"`
	MaxTokens      int                 `json:"max_tokens"`
	Temperature    float64             `json:"temperature"`
	ResponseFormat *wireResponseFormat `json:"response_format,omitempty"`
}

func (p *provider) Complete(ctx context.Context, modelName string, r model.Request) (model.Reply, error) {
	body := wireRequest{Model: modelName, MaxTokens: r.MaxTokens, Temperature: r.Temperature}
	if sys := r.StablePrefix + r.System; sys != "" {
		body.Messages = append(body.Messages, wireMessage{Role: "system", Content: sys})
	}
	for _, m := range r.Messages {
		body.Messages = append(body.Messages, wireMessage{Role: m.Role, Content: m.Content})
	}
	if len(r.Schema) > 0 {
		body.ResponseFormat = &wireResponseFormat{Type: "json_schema", JSONSchema: wireSchema{Name: "purser_output", Schema: json.RawMessage(r.Schema), Strict: true}}
	}
	data, err := json.Marshal(body)
	if err != nil {
		return model.Reply{}, &model.Error{Code: "bad_request", Detail: err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint("chat/completions"), bytes.NewReader(data))
	if err != nil {
		return model.Reply{}, &model.Error{Code: "bad_request", Detail: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	p.setAuth(req)
	resp, err := p.client.Do(req)
	if err != nil {
		return model.Reply{}, &model.Error{Code: "provider_unavailable", Detail: err.Error()}
	}
	defer func() { _ = resp.Body.Close() }()
	raw, readErr := io.ReadAll(resp.Body)
	ok := resp.StatusCode >= 200 && resp.StatusCode < 300
	if ok && readErr != nil {
		return model.Reply{}, &model.Error{Code: "provider_unavailable", Detail: readErr.Error()}
	}
	if !ok {
		return model.Reply{}, httpError(resp.StatusCode, raw)
	}
	return parseReply(raw)
}

func (p *provider) setAuth(req *http.Request) {
	if p.apiKeyEnv == "" {
		return
	}
	if key := os.Getenv(p.apiKeyEnv); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
}

func httpError(status int, body []byte) error {
	detail := body
	if len(detail) > 512 {
		detail = detail[:512]
	}
	code := "bad_request"
	switch {
	case status == http.StatusTooManyRequests:
		code = "throttled"
	case status >= 500:
		code = "provider_unavailable"
	}
	return &model.Error{Code: code, Detail: string(detail)}
}

type wireUsage struct {
	PromptTokens        *int64 `json:"prompt_tokens"`
	CompletionTokens    *int64 `json:"completion_tokens"`
	PromptTokensDetails *struct {
		CachedTokens *int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

type wireReply struct {
	Choices []struct {
		Message struct {
			Content *string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage *wireUsage `json:"usage"`
}

func parseReply(raw []byte) (model.Reply, error) {
	var r wireReply
	if err := json.Unmarshal(raw, &r); err != nil {
		return model.Reply{}, &model.Error{Code: "bad_reply", Detail: err.Error()}
	}
	if len(r.Choices) == 0 || r.Choices[0].Message.Content == nil || *r.Choices[0].Message.Content == "" {
		return model.Reply{}, &model.Error{Code: "bad_reply", Detail: "no content"}
	}
	if r.Usage == nil || r.Usage.PromptTokens == nil || r.Usage.CompletionTokens == nil {
		return model.Reply{}, &model.Error{Code: "bad_reply", Detail: "no usage"}
	}
	prompt, output := *r.Usage.PromptTokens, *r.Usage.CompletionTokens
	var cached int64
	if d := r.Usage.PromptTokensDetails; d != nil && d.CachedTokens != nil {
		cached = *d.CachedTokens
	}
	if prompt < 0 || output < 0 || cached < 0 || cached > prompt {
		return model.Reply{}, &model.Error{Code: "bad_reply", Detail: "invalid token count"}
	}
	return model.Reply{Text: *r.Choices[0].Message.Content, InputTokens: prompt - cached, CachedTokens: cached, OutputTokens: output}, nil
}

func (p *provider) Health(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.endpoint("models"), nil)
	if err != nil {
		return &model.Error{Code: "provider_unavailable", Detail: err.Error()}
	}
	p.setAuth(req)
	resp, err := p.client.Do(req)
	if err != nil {
		return &model.Error{Code: "provider_unavailable", Detail: err.Error()}
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &model.Error{Code: "provider_unavailable", Detail: fmt.Sprintf("status %d", resp.StatusCode)}
	}
	return nil
}
