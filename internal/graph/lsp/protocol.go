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

type textDocumentIdentifier struct {
	URI string `json:"uri"`
}

type textDocumentItem struct {
	URI        string `json:"uri"`
	LanguageID string `json:"languageId"`
	Version    int    `json:"version"`
	Text       string `json:"text"`
}

type didOpenParams struct {
	TextDocument textDocumentItem `json:"textDocument"`
}

type textDocumentPositionParams struct {
	TextDocument textDocumentIdentifier `json:"textDocument"`
	Position     lspPosition            `json:"position"`
}

type referenceContext struct {
	IncludeDeclaration bool `json:"includeDeclaration"`
}

type referenceParams struct {
	TextDocument textDocumentIdentifier `json:"textDocument"`
	Position     lspPosition            `json:"position"`
	Context      referenceContext       `json:"context"`
}

type renameParams struct {
	TextDocument textDocumentIdentifier `json:"textDocument"`
	Position     lspPosition            `json:"position"`
	NewName      string                 `json:"newName"`
}

type workspaceSymbolParams struct {
	Query string `json:"query"`
}

type cancelParams struct {
	ID uint64 `json:"id"`
}

type workspaceFolder struct {
	URI  string `json:"uri"`
	Name string `json:"name"`
}

type initializeParams struct {
	ProcessID        int               `json:"processId"`
	RootURI          string            `json:"rootUri"`
	WorkspaceFolders []workspaceFolder `json:"workspaceFolders,omitempty"`
	Capabilities     map[string]any    `json:"capabilities"`
}

type initializeResult struct {
	Capabilities struct {
		RenameProvider json.RawMessage `json:"renameProvider"`
	} `json:"capabilities"`
}

func clientCapabilities() map[string]any {
	return map[string]any{
		"general": map[string]any{
			"positionEncodings": []string{"utf-16"},
		},
		"textDocument": map[string]any{
			"hover": map[string]any{
				"contentFormat": []string{"markdown", "plaintext"},
			},
			"definition": map[string]any{},
			"references": map[string]any{},
			"rename": map[string]any{
				"prepareSupport": true,
			},
		},
		"workspace": map[string]any{
			"symbol": map[string]any{},
		},
	}
}

func supportsPrepareRename(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return true
	}
	if bytes.Equal(trimmed, []byte("false")) || bytes.Equal(trimmed, []byte("true")) {
		return false
	}
	var opts struct {
		PrepareProvider *bool `json:"prepareProvider"`
	}
	if err := json.Unmarshal(trimmed, &opts); err == nil && opts.PrepareProvider != nil {
		return *opts.PrepareProvider
	}
	return true
}

func isPrepareRenameOK(raw json.RawMessage) (bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false, nil
	}
	var res struct {
		DefaultBehavior *bool `json:"defaultBehavior"`
	}
	if err := json.Unmarshal(trimmed, &res); err != nil {
		return false, err
	}
	if res.DefaultBehavior != nil && !*res.DefaultBehavior {
		return false, nil
	}
	return true, nil
}

func decodeLocations(raw json.RawMessage, cache *lineCache) ([]Location, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	type rawLoc struct {
		URI                  string    `json:"uri"`
		Range                lspRange  `json:"range"`
		TargetURI            string    `json:"targetUri"`
		TargetRange          *lspRange `json:"targetRange"`
		TargetSelectionRange *lspRange `json:"targetSelectionRange"`
	}
	var items []rawLoc
	if trimmed[0] == '{' {
		var single rawLoc
		if err := json.Unmarshal(trimmed, &single); err != nil {
			return nil, err
		}
		items = []rawLoc{single}
	} else {
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, err
		}
	}
	out := make([]Location, 0, len(items))
	for _, item := range items {
		uri := item.URI
		rng := item.Range
		if item.TargetURI != "" {
			uri = item.TargetURI
			if item.TargetSelectionRange != nil {
				rng = *item.TargetSelectionRange
			} else if item.TargetRange != nil {
				rng = *item.TargetRange
			}
		}
		path := uriToPath(uri)
		out = append(out, Location{
			Path:  path,
			Range: cache.fromLSPRange(path, rng),
		})
	}
	return out, nil
}

func decodeMarkedString(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return "", err
		}
		return s, nil
	}
	var obj struct {
		Language *string `json:"language"`
		Value    string  `json:"value"`
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return "", err
	}
	if obj.Language != nil {
		return "```" + *obj.Language + "\n" + obj.Value + "\n```", nil
	}
	return obj.Value, nil
}

func decodeHover(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	var h struct {
		Contents json.RawMessage `json:"contents"`
	}
	if err := json.Unmarshal(trimmed, &h); err != nil {
		return "", err
	}
	contents := bytes.TrimSpace(h.Contents)
	if len(contents) == 0 || bytes.Equal(contents, []byte("null")) {
		return "", nil
	}
	if contents[0] == '[' {
		var entries []json.RawMessage
		if err := json.Unmarshal(contents, &entries); err != nil {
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
	return decodeMarkedString(contents)
}

func decodeSymbols(raw json.RawMessage, cache *lineCache) ([]Symbol, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var items []struct {
		Name     string `json:"name"`
		Kind     int    `json:"kind"`
		Location struct {
			URI   string    `json:"uri"`
			Range *lspRange `json:"range"`
		} `json:"location"`
	}
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, err
	}
	out := make([]Symbol, 0, len(items))
	for _, item := range items {
		path := uriToPath(item.Location.URI)
		loc := Location{Path: path}
		if item.Location.Range != nil {
			loc.Range = cache.fromLSPRange(path, *item.Location.Range)
		}
		out = append(out, Symbol{
			Name:     item.Name,
			Kind:     SymbolKind(item.Kind),
			Location: loc,
		})
	}
	return out, nil
}

func decodeWorkspaceEdit(raw json.RawMessage, cache *lineCache) ([]Edit, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	type textEdit struct {
		Range   lspRange `json:"range"`
		NewText string   `json:"newText"`
	}
	var ws struct {
		Changes         map[string][]textEdit `json:"changes"`
		DocumentChanges []json.RawMessage     `json:"documentChanges"`
	}
	if err := json.Unmarshal(trimmed, &ws); err != nil {
		return nil, err
	}
	var out []Edit
	if len(ws.DocumentChanges) > 0 {
		for _, entry := range ws.DocumentChanges {
			var docEdit struct {
				Kind         string `json:"kind"`
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
				Edits []textEdit `json:"edits"`
			}
			if err := json.Unmarshal(entry, &docEdit); err != nil {
				return nil, err
			}
			if docEdit.Kind != "" || docEdit.TextDocument.URI == "" {
				continue
			}
			path := uriToPath(docEdit.TextDocument.URI)
			for _, e := range docEdit.Edits {
				out = append(out, Edit{
					Path:    path,
					Range:   cache.fromLSPRange(path, e.Range),
					NewText: e.NewText,
				})
			}
		}
		return out, nil
	}
	for _, uri := range slices.Sorted(maps.Keys(ws.Changes)) {
		path := uriToPath(uri)
		for _, e := range ws.Changes[uri] {
			out = append(out, Edit{
				Path:    path,
				Range:   cache.fromLSPRange(path, e.Range),
				NewText: e.NewText,
			})
		}
	}
	return out, nil
}
