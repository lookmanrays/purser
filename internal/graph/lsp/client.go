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
	cfg  Config
	mu   sync.Mutex
	cond *sync.Cond

	closed   bool
	crashed  bool
	restarts int

	sess           *session
	starting       bool
	cancelStarting context.CancelFunc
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
	c := &Client{cfg: copied}
	c.cond = sync.NewCond(&c.mu)
	return c, nil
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
		docs, err := syncQuery(callCtx, s, absPath)
		if err != nil {
			return err
		}
		cache = cacheFromDocs(docs)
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

// Close shuts down the client. An in-flight start is cancelled so the
// shutdown deadline covers initialization as well as handshake and exit.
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
	for c.starting {
		if c.cancelStarting != nil {
			c.cancelStarting()
		}
		c.cond.Wait()
	}
	s := c.sess
	c.sess = nil
	c.cond.Broadcast()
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
		docs, err := syncQuery(callCtx, s, absPath)
		if err != nil {
			return err
		}
		cache = cacheFromDocs(docs)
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
		if s != nil {
			s.invalidate()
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

// ensureSession returns a live session; only one starter runs at a time and
// a failed start consumes the one restart allowance before another is tried.
func (c *Client) ensureSession(ctx context.Context) (*session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		if c.closed || c.crashed {
			return nil, clientError("server_crashed", "language server unavailable")
		}
		if c.sess != nil && !c.sess.disconnected() {
			return c.sess, nil
		}
		if c.sess != nil {
			if !c.recordCrashLocked() {
				return nil, clientError("server_crashed", "language server exited twice")
			}
		}
		if c.starting {
			if waitErr := condWait(ctx, c.cond); waitErr != nil {
				return nil, waitErr
			}
			continue
		}
		c.starting = true
		startCtx, cancel := context.WithCancel(context.Background())
		c.cancelStarting = cancel
		c.mu.Unlock()
		s, startErr := startSession(startCtx, c.cfg)
		c.mu.Lock()
		cancel()
		c.starting = false
		c.cancelStarting = nil
		c.cond.Broadcast()
		if c.closed {
			if s != nil {
				c.mu.Unlock()
				_ = s.shutdown()
				c.mu.Lock()
			}
			return nil, clientError("server_crashed", "language server unavailable")
		}
		if startErr != nil {
			if !c.recordCrashLocked() {
				return nil, clientError("server_crashed", startErr.Error())
			}
			continue
		}
		c.sess = s
		return s, nil
	}
}

func (c *Client) recordCrashLocked() bool {
	if c.sess != nil {
		c.sess.invalidate()
		c.sess = nil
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

// syncQuery syncs absPath and every other currently-open document so a
// cross-file query returns ranges that decode against the revisions the
// server used, not against fresh disk contents.
func syncQuery(ctx context.Context, s *session, absPath string) (map[string]*openedDoc, error) {
	primary, err := s.syncDocument(ctx, absPath)
	if err != nil {
		return nil, err
	}
	docs := map[string]*openedDoc{absPath: primary}
	for _, other := range s.openedPaths() {
		if other == absPath {
			continue
		}
		doc, err := s.syncDocument(ctx, other)
		if err != nil {
			return nil, err
		}
		docs[other] = doc
	}
	return docs, nil
}

func cacheFromDocs(docs map[string]*openedDoc) *lineCache {
	cache := newLineCache()
	for path, doc := range docs {
		cache.files[path] = doc.lines
	}
	return cache
}

// condWait blocks on cond until signal or ctx expiry; a helper goroutine
// broadcasts on ctx.Done so a stalled start does not hold a waiter forever.
func condWait(ctx context.Context, cond *sync.Cond) error {
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			cond.L.Lock()
			cond.Broadcast()
			cond.L.Unlock()
		case <-done:
		}
	}()
	cond.Wait()
	close(done)
	return ctx.Err()
}
