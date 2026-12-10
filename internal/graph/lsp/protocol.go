package lsp

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

type lspPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type lspRange struct {
	Start lspPosition `json:"start"`
	End   lspPosition `json:"end"`
}

func nonNullJSON(raw json.RawMessage) []byte {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || bytes.Equal(t, []byte("null")) {
		return nil
	}
	return t
}

func supportsPrepareRename(raw json.RawMessage) bool {
	t := nonNullJSON(raw)
	if t == nil {
		return true
	}
	if bytes.Equal(t, []byte("false")) || bytes.Equal(t, []byte("true")) {
		return false
	}
	var opts struct {
		PrepareProvider *bool `json:"prepareProvider"`
	}
	if json.Unmarshal(t, &opts) == nil && opts.PrepareProvider != nil {
		return *opts.PrepareProvider
	}
	return true
}

func unmarshalNonNull(raw json.RawMessage, dst any) (bool, error) {
	t := nonNullJSON(raw)
	if t == nil {
		return false, nil
	}
	return true, json.Unmarshal(t, dst)
}

// rawPosition and rawRange validate that each wire endpoint actually carries
// its required line and character fields, so an empty "{}" does not satisfy a
// Range.
type rawPosition struct {
	Line      *int `json:"line"`
	Character *int `json:"character"`
}

type rawRange struct {
	Start *rawPosition `json:"start"`
	End   *rawPosition `json:"end"`
}

func (p *rawPosition) complete() bool {
	return p != nil && p.Line != nil && p.Character != nil
}

func (r *rawRange) complete() bool {
	return r != nil && r.Start.complete() && r.End.complete()
}

func isPrepareRenameOK(raw json.RawMessage) (bool, error) {
	var res struct {
		Start           *rawPosition `json:"start"`
		End             *rawPosition `json:"end"`
		Range           *rawRange    `json:"range"`
		Placeholder     *string      `json:"placeholder"`
		DefaultBehavior *bool        `json:"defaultBehavior"`
	}
	ok, err := unmarshalNonNull(raw, &res)
	if err != nil || !ok {
		return false, err
	}
	switch {
	case res.DefaultBehavior != nil:
		return *res.DefaultBehavior, nil
	case res.Range != nil:
		return res.Range.complete() && res.Placeholder != nil, nil
	case res.Start.complete() && res.End.complete():
		return true, nil
	}
	return false, nil
}

func decodeLocations(raw json.RawMessage, cache *lineCache) ([]Location, error) {
	t := nonNullJSON(raw)
	if t == nil {
		return nil, nil
	}
	type rawLoc struct {
		URI, TargetURI                    string
		Range                             lspRange
		TargetRange, TargetSelectionRange *lspRange
	}
	var items []rawLoc
	if t[0] == '{' {
		items = make([]rawLoc, 1)
		if err := json.Unmarshal(t, &items[0]); err != nil {
			return nil, err
		}
	} else if err := json.Unmarshal(t, &items); err != nil {
		return nil, err
	}
	out := make([]Location, 0, len(items))
	for _, it := range items {
		uri, rng := it.URI, it.Range
		if it.TargetURI != "" {
			uri = it.TargetURI
			if it.TargetSelectionRange != nil {
				rng = *it.TargetSelectionRange
			} else if it.TargetRange != nil {
				rng = *it.TargetRange
			}
		}
		path := uriToPath(uri)
		out = append(out, Location{Path: path, Range: cache.fromLSPRange(path, rng)})
	}
	return out, nil
}

func decodeMarkedString(raw json.RawMessage) (string, error) {
	t := nonNullJSON(raw)
	if t == nil {
		return "", nil
	}
	if t[0] == '"' {
		var s string
		if err := json.Unmarshal(t, &s); err != nil {
			return "", err
		}
		return s, nil
	}
	var obj struct {
		Language *string
		Value    string
	}
	if err := json.Unmarshal(t, &obj); err != nil {
		return "", err
	}
	if obj.Language != nil {
		return "```" + *obj.Language + "\n" + obj.Value + "\n```", nil
	}
	return obj.Value, nil
}

func decodeHover(raw json.RawMessage) (string, error) {
	var h struct{ Contents json.RawMessage }
	ok, err := unmarshalNonNull(raw, &h)
	if err != nil || !ok {
		return "", err
	}
	c := nonNullJSON(h.Contents)
	if c == nil {
		return "", nil
	}
	if c[0] != '[' {
		return decodeMarkedString(c)
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(c, &entries); err != nil {
		return "", err
	}
	parts := make([]string, 0, len(entries))
	for _, entry := range entries {
		part, err := decodeMarkedString(entry)
		if err != nil {
			return "", err
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "\n\n"), nil
}

func decodeSymbols(raw json.RawMessage, cache *lineCache) ([]Symbol, error) {
	var items []struct {
		Name     string
		Kind     int
		Location struct {
			URI   string
			Range *lspRange
		}
	}
	ok, err := unmarshalNonNull(raw, &items)
	if err != nil || !ok {
		return nil, err
	}
	out := make([]Symbol, 0, len(items))
	for _, it := range items {
		path := uriToPath(it.Location.URI)
		loc := Location{Path: path}
		if it.Location.Range != nil {
			loc.Range = cache.fromLSPRange(path, *it.Location.Range)
		}
		out = append(out, Symbol{Name: it.Name, Kind: SymbolKind(it.Kind), Location: loc})
	}
	return out, nil
}

func decodeWorkspaceEdit(raw json.RawMessage, cache *lineCache) ([]Edit, error) {
	type textEdit struct {
		Range   lspRange
		NewText string
	}
	var ws struct {
		Changes         map[string][]textEdit
		DocumentChanges []struct {
			Kind         string
			TextDocument struct{ URI string }
			Edits        []textEdit
		}
	}
	ok, err := unmarshalNonNull(raw, &ws)
	if err != nil || !ok {
		return nil, err
	}
	var out []Edit
	appendEdits := func(uri string, edits []textEdit) {
		path := uriToPath(uri)
		for _, e := range edits {
			out = append(out, Edit{Path: path, Range: cache.fromLSPRange(path, e.Range), NewText: e.NewText})
		}
	}
	if len(ws.DocumentChanges) > 0 {
		for _, dc := range ws.DocumentChanges {
			if dc.Kind == "" && dc.TextDocument.URI != "" {
				appendEdits(dc.TextDocument.URI, dc.Edits)
			}
		}
		return out, nil
	}
	for _, uri := range slices.Sorted(maps.Keys(ws.Changes)) {
		appendEdits(uri, ws.Changes[uri])
	}
	return out, nil
}
