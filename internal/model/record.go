package model

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strconv"
)

type recordMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type recordRequest struct {
	Provider     string          `json:"provider"`
	Model        string          `json:"model"`
	StablePrefix string          `json:"stable_prefix"`
	System       string          `json:"system"`
	Messages     []recordMessage `json:"messages"`
	Schema       string          `json:"schema"`
	MaxTokens    int             `json:"max_tokens"`
	Temperature  string          `json:"temperature"`
}

type recordReply struct {
	Text             string `json:"text"`
	InputTokens      *int64 `json:"input_tokens"`
	CacheWriteTokens *int64 `json:"cache_write_tokens"`
	CachedTokens     *int64 `json:"cached_tokens"`
	OutputTokens     *int64 `json:"output_tokens"`
}

type record struct {
	Key      string        `json:"key"`
	Provider string        `json:"provider"`
	Model    string        `json:"model"`
	Request  recordRequest `json:"request"`
	Reply    recordReply   `json:"reply"`
}

func recordInput(provider, model string, r Request) recordRequest {
	var compact bytes.Buffer
	_ = json.Compact(&compact, r.Schema)
	messages := make([]recordMessage, len(r.Messages))
	for i, m := range r.Messages {
		messages[i] = recordMessage(m)
	}
	return recordRequest{provider, model, r.StablePrefix, r.System, messages, compact.String(), r.MaxTokens, strconv.FormatFloat(r.Temperature, 'g', -1, 64)}
}

func (r recordRequest) key() string {
	data, _ := json.Marshal(r) // All fields have infallible JSON encodings.
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

// ReplayKey is the record file name, without .json, for one provider call.
func ReplayKey(provider, model string, r Request) string {
	return recordInput(provider, model, r).key()
}

func readRecord(dir string, spec Spec, r Request) (Reply, error) {
	key := ReplayKey(spec.Provider, spec.Name, r)
	data, err := os.ReadFile(filepath.Join(dir, key+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return Reply{}, &Error{Code: "replay_missing", Detail: key}
	}
	var rec record
	if err == nil {
		err = jsonv2.Unmarshal(data, &rec, jsonv2.RejectUnknownMembers(true))
	}
	if err != nil {
		return Reply{}, &Error{Code: "bad_reply", Detail: err.Error()}
	}
	p := rec.Reply
	if rec.Key != key || rec.Provider != spec.Provider || rec.Model != spec.Name || rec.Request.key() != key ||
		p.InputTokens == nil || p.CacheWriteTokens == nil || p.CachedTokens == nil || p.OutputTokens == nil {
		return Reply{}, &Error{Code: "bad_reply", Detail: "record does not match request or lacks token counts"}
	}
	return Reply{p.Text, *p.InputTokens, *p.CacheWriteTokens, *p.CachedTokens, *p.OutputTokens}, nil
}

func writeRecord(dir string, spec Spec, r Request, p Reply) error {
	req := recordInput(spec.Provider, spec.Name, r)
	key := req.key()
	data, _ := json.Marshal(record{key, spec.Provider, spec.Name, req, recordReply{p.Text, &p.InputTokens, &p.CacheWriteTokens, &p.CachedTokens, &p.OutputTokens}})
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".model-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(data)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, key+".json"))
}
