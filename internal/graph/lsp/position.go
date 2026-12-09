package lsp

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

var langByExt = map[string]string{
	".go": "go", ".ts": "typescript", ".mts": "typescript", ".cts": "typescript",
	".tsx": "typescriptreact", ".js": "javascript", ".mjs": "javascript",
	".cjs": "javascript", ".jsx": "javascriptreact", ".py": "python",
}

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
	if hasDriveLetterPrefix(p) {
		p = p[1:]
	}
	return filepath.FromSlash(p)
}

// hasDriveLetterPrefix reports whether p starts with a Windows drive-letter
// absolute prefix such as "/C:" or "/C:/...". Non-letter bytes before ':'
// and other POSIX paths with ':' keep their leading slash.
func hasDriveLetterPrefix(p string) bool {
	if len(p) < 3 || p[0] != '/' || p[2] != ':' {
		return false
	}
	c := p[1]
	if !(('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z')) {
		return false
	}
	return len(p) == 3 || p[3] == '/'
}

func languageID(path string) string {
	if id, ok := langByExt[strings.ToLower(filepath.Ext(path))]; ok {
		return id
	}
	return "plaintext"
}

type lineCache struct{ files map[string][]string }

func newLineCache() *lineCache { return &lineCache{files: make(map[string][]string)} }

func splitLines(content string) []string {
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSuffix(line, "\r")
	}
	return lines
}

func (c *lineCache) linesForPath(path string) []string {
	if c == nil {
		return nil
	}
	if c.files == nil {
		c.files = make(map[string][]string)
	}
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

func runeUTF16Len(r rune) int {
	if n := utf16.RuneLen(r); n > 0 {
		return n
	}
	return 1
}

func byteToUTF16(line string, byteCol int) int {
	u16 := 0
	for i, r := range line {
		if i >= byteCol {
			break
		}
		u16 += runeUTF16Len(r)
	}
	return u16
}

func utf16ToByte(line string, utf16Col int) int {
	if utf16Col <= 0 {
		return 0
	}
	u16 := 0
	for i, r := range line {
		n := runeUTF16Len(r)
		if u16 >= utf16Col || u16+n > utf16Col {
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
	lines, char := c.linesForPath(path), col
	if line-1 < len(lines) {
		char = byteToUTF16(lines[line-1], col)
	}
	return lspPosition{Line: line - 1, Character: char}, nil
}

func (c *lineCache) fromLSPRange(path string, r lspRange) struct{ StartLine, StartCol, EndLine, EndCol int } {
	lines := c.linesForPath(path)
	conv := func(p lspPosition) int {
		if p.Line >= 0 && p.Line < len(lines) {
			return utf16ToByte(lines[p.Line], p.Character)
		}
		return p.Character
	}
	return struct{ StartLine, StartCol, EndLine, EndCol int }{
		StartLine: r.Start.Line + 1, StartCol: conv(r.Start),
		EndLine: r.End.Line + 1, EndCol: conv(r.End),
	}
}
