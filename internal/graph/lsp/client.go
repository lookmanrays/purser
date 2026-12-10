package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"

	"github.com/sourcegraph/jsonrpc2"
)

// Client provides queries for a language server.
type Client struct {
	cfg      Config
	mu       sync.Mutex
	closed   bool
	crashed  bool
	restarts int
	sess     *session
}

// Start configures a language-server client.
func Start(_ context.Context, cfg Config) (*Client, error) {
	if len(cfg.Command) == 0 || cfg.Command[0] == "" {
		return nil, clientError("server_crashed", "empty server command")
	}
	root := cfg.Root
	if root == "" {
		root = "."
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, clientError("server_crashed", err.Error())
	}
	copied := cfg
	copied.Command, copied.Root = slices.Clone(cfg.Command), absRoot
	return &Client{cfg: copied}, nil
}

// Definition finds the definitions at a position.
func (c *Client) Definition(ctx context.Context, path string, line, col int) ([]Location, error) {
	return c.docLocations(ctx, path, line, col, "textDocument/definition", docPosParams)
}

// References finds the references at a position.
func (c *Client) References(ctx context.Context, path string, line, col int, includeDecl bool) ([]Location, error) {
	return c.docLocations(ctx, path, line, col, "textDocument/references", func(uri string, pos lspPosition) map[string]any {
		p := docPosParams(uri, pos)
		p["context"] = map[string]bool{"includeDeclaration": includeDecl}
		return p
	})
}

func (c *Client) docLocations(ctx context.Context, path string, line, col int, method string, paramsFn func(string, lspPosition) map[string]any) ([]Location, error) {
	raw, cache, err := c.docCall(ctx, path, line, col, method, paramsFn)
	if err != nil {
		return nil, err
	}
	locs, err := decodeLocations(raw, cache)
	if err != nil {
		return nil, clientError("server_error", err.Error())
	}
	return locs, nil
}

// Hover returns the hover text at a position.
func (c *Client) Hover(ctx context.Context, path string, line, col int) (string, error) {
	raw, _, err := c.docCall(ctx, path, line, col, "textDocument/hover", docPosParams)
	if err != nil {
		return "", err
	}
	text, err := decodeHover(raw)
	if err != nil {
		return "", clientError("server_error", err.Error())
	}
	return text, nil
}

// WorkspaceSymbols finds workspace symbols matching a query.
func (c *Client) WorkspaceSymbols(ctx context.Context, query string) ([]Symbol, error) {
	var raw json.RawMessage
	err := c.callWithRetry(ctx, func(callCtx context.Context, s *session) error {
		return s.call(callCtx, "workspace/symbol", map[string]string{"query": query}, &raw)
	})
	if err != nil {
		return nil, err
	}
	syms, err := decodeSymbols(raw, newLineCache())
	if err != nil {
		return nil, clientError("server_error", err.Error())
	}
	return syms, nil
}

// Rename previews the edits for a rename.
func (c *Client) Rename(ctx context.Context, path string, line, col int, newName string) ([]Edit, error) {
	absPath := resolvePath(c.cfg.Root, path)
	uri := pathToURI(absPath)
	var raw json.RawMessage
	var cache *lineCache
	err := c.callWithRetry(ctx, func(callCtx context.Context, s *session) error {
		doc, err := s.syncDocument(callCtx, absPath)
		if err != nil {
			return err
		}
		cache = cacheFromDoc(absPath, doc)
		pos, err := cache.toLSPPosition(absPath, line, col)
		if err != nil {
			return err
		}
		if s.supportsPR {
			var prepRaw json.RawMessage
			if err := s.call(callCtx, "textDocument/prepareRename", docPosParams(uri, pos), &prepRaw); err != nil {
				return err
			}
			ok, err := isPrepareRenameOK(prepRaw)
			if err != nil {
				return clientError("server_error", err.Error())
			}
			if !ok {
				return clientError("rename_rejected", fmt.Sprintf("rename rejected at %s:%d:%d", path, line, col))
			}
		}
		p := docPosParams(uri, pos)
		p["newName"] = newName
		return s.call(callCtx, "textDocument/rename", p, &raw)
	})
	if err != nil {
		return nil, err
	}
	edits, err := decodeWorkspaceEdit(raw, cache)
	if err != nil {
		return nil, clientError("server_error", err.Error())
	}
	return edits, nil
}

// Close shuts down the client.
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	s := c.sess
	c.sess = nil
	c.mu.Unlock()
	if s == nil {
		return nil
	}
	return s.shutdown()
}

func (c *Client) docCall(ctx context.Context, path string, line, col int, method string, paramsFn func(string, lspPosition) map[string]any) (json.RawMessage, *lineCache, error) {
	absPath := resolvePath(c.cfg.Root, path)
	uri := pathToURI(absPath)
	var raw json.RawMessage
	var cache *lineCache
	err := c.callWithRetry(ctx, func(callCtx context.Context, s *session) error {
		doc, err := s.syncDocument(callCtx, absPath)
		if err != nil {
			return err
		}
		cache = cacheFromDoc(absPath, doc)
		pos, err := cache.toLSPPosition(absPath, line, col)
		if err != nil {
			return err
		}
		return s.call(callCtx, method, paramsFn(uri, pos), &raw)
	})
	if err != nil {
		return nil, nil, err
	}
	return raw, cache, nil
}

// callContext applies Config.Timeout as one deadline that covers session
// startup, dispatch, response and any retry after a crash. jsonrpc2 writes
// synchronously, so callers that honor this ctx return within the deadline
// even when stdin backpressure would otherwise stall the goroutine.
func (c *Client) callContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c.cfg.Timeout > 0 {
		return context.WithTimeout(ctx, c.cfg.Timeout)
	}
	return context.WithCancel(ctx)
}

func (c *Client) callWithRetry(ctx context.Context, fn func(context.Context, *session) error) error {
	callCtx, cancel := c.callContext(ctx)
	defer cancel()
	for {
		s, err := c.ensureSession(callCtx)
		if err == nil {
			err = fn(callCtx, s)
			if err == nil {
				return nil
			}
		}
		if mapped := mapCallError(callCtx, err); mapped != nil {
			return mapped
		}
		if !c.handleCrash(s) {
			return clientError("server_crashed", err.Error())
		}
	}
}

func mapCallError(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(ctx.Err(), context.Canceled) {
		return clientError("timeout", err.Error())
	}
	var lspErr *Error
	if errors.As(err, &lspErr) {
		return lspErr
	}
	var rpcErr *jsonrpc2.Error
	if errors.As(err, &rpcErr) {
		msg := rpcErr.Message
		if msg == "" {
			msg = rpcErr.Error()
		}
		return &Error{Code: "server_error", RPCCode: int(rpcErr.Code), Message: msg}
	}
	return nil
}

func (c *Client) ensureSession(ctx context.Context) (*session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.crashed {
		return nil, clientError("server_crashed", "language server unavailable")
	}
	if c.sess != nil {
		if !c.sess.disconnected() {
			return c.sess, nil
		}
		if !c.recordCrashLocked(c.sess) {
			return nil, clientError("server_crashed", "language server exited twice")
		}
	}
	s, err := startSession(ctx, c.cfg)
	if err != nil {
		return nil, err
	}
	c.sess = s
	return s, nil
}

func (c *Client) handleCrash(s *session) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	return c.recordCrashLocked(s)
}

// recordCrashLocked binds the single-restart budget to a specific session, so
// concurrent callers that observe the same server exit share one recovery
// instead of each consuming the restart allowance.
func (c *Client) recordCrashLocked(s *session) bool {
	if s != nil && c.sess != s {
		// Another caller already handled this session's crash. Let this
		// caller retry against whatever c.sess now points to.
		return !c.crashed
	}
	if s != nil {
		c.sess = nil
		s.stop(false)
	}
	if c.restarts >= 1 {
		c.crashed = true
		return false
	}
	c.restarts++
	return true
}

func docPosParams(uri string, pos lspPosition) map[string]any {
	return map[string]any{"textDocument": map[string]string{"uri": uri}, "position": pos}
}

// cacheFromDoc builds a line cache that resolves absPath against the snapshot
// the server holds, so UTF-16 columns convert against the same text the
// server did and offsets never describe a newer revision.
func cacheFromDoc(absPath string, doc *openedDoc) *lineCache {
	cache := newLineCache()
	cache.files[absPath] = doc.lines
	return cache
}
