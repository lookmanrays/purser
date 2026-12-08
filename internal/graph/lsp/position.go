package lsp

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

func resolvePath(root, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Clean(filepath.Join(root, path))
}

func pathToURI(absPath string) string {
	slash := filepath.ToSlash(absPath)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	return (&url.URL{Scheme: "file", Path: slash}).String()
}

func uriToPath(rawURI string) string {
	u, err := url.Parse(rawURI)
	if err != nil || u.Scheme != "file" {
		return rawURI
	}
	p := u.Path
	// Handle Windows-style /C:/... paths safely if encountered.
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p)
}

var langByExt = map[string]string{
	".go":  "go",
	".ts":  "typescript",
	".mts": "typescript",
	".cts": "typescript",
	".tsx": "typescriptreact",
	".js":  "javascript",
	".mjs": "javascript",
	".cjs": "javascript",
	".jsx": "javascriptreact",
	".py":  "python",
}

func languageID(path string) string {
	if id, ok := langByExt[strings.ToLower(filepath.Ext(path))]; ok {
		return id
	}
	return "plaintext"
}

type lineCache struct {
	files map[string][]string
}

func newLineCache() *lineCache {
	return &lineCache{files: make(map[string][]string)}
}

func splitLines(content string) []string {
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSuffix(line, "\r")
	}
	return lines
}

func (c *lineCache) linesForPath(path string) []string {
	if lines, ok := c.files[path]; ok {
		return lines
	}
	data, err := os.ReadFile(path)
	if err != nil {
		c.files[path] = nil
		return nil
	}
	lines := splitLines(string(data))
	c.files[path] = lines
	return lines
}

func byteToUTF16(line string, byteCol int) int {
	if byteCol <= 0 {
		return 0
	}
	u16 := 0
	for i, r := range line {
		if i >= byteCol {
			break
		}
		if n := utf16.RuneLen(r); n > 0 {
			u16 += n
		} else {
			u16++
		}
	}
	return u16
}

func utf16ToByte(line string, utf16Col int) int {
	if utf16Col <= 0 {
		return 0
	}
	u16 := 0
	for i, r := range line {
		if u16 >= utf16Col {
			return i
		}
		n := utf16.RuneLen(r)
		if n < 0 {
			n = 1
		}
		if u16+n > utf16Col {
			return i
		}
		u16 += n
	}
	return len(line)
}

func (c *lineCache) toLSPPosition(path string, line, col int) (lspPosition, error) {
	if line < 1 || col < 0 {
		return lspPosition{}, clientError("server_error", "invalid 1-based line or negative column")
	}
	lines := c.linesForPath(path)
	char := col
	if line-1 < len(lines) {
		char = byteToUTF16(lines[line-1], col)
	}
	return lspPosition{Line: line - 1, Character: char}, nil
}

func (c *lineCache) fromLSPRange(path string, r lspRange) struct{ StartLine, StartCol, EndLine, EndCol int } {
	lines := c.linesForPath(path)
	startCol := r.Start.Character
	if r.Start.Line >= 0 && r.Start.Line < len(lines) {
		startCol = utf16ToByte(lines[r.Start.Line], r.Start.Character)
	}
	endCol := r.End.Character
	if r.End.Line >= 0 && r.End.Line < len(lines) {
		endCol = utf16ToByte(lines[r.End.Line], r.End.Character)
	}
	return struct{ StartLine, StartCol, EndLine, EndCol int }{
		StartLine: r.Start.Line + 1,
		StartCol:  startCol,
		EndLine:   r.End.Line + 1,
		EndCol:    endCol,
	}
}
