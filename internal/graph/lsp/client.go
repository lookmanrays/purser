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
	cfg Config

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
	copied.Command = slices.Clone(cfg.Command)
	copied.Root = absRoot
	return &Client{cfg: copied}, nil
}

// Definition finds the definitions at a position.
func (c *Client) Definition(ctx context.Context, path string, line, col int) ([]Location, error) {
	raw, cache, err := c.docCall(ctx, path, line, col, "textDocument/definition", func(uri string, pos lspPosition) any {
		return textDocumentPositionParams{TextDocument: textDocumentIdentifier{URI: uri}, Position: pos}
	})
	if err != nil {
		return nil, err
	}
	locs, err := decodeLocations(raw, cache)
	if err != nil {
		return nil, clientError("server_error", err.Error())
	}
	return locs, nil
}

// References finds the references at a position.
func (c *Client) References(ctx context.Context, path string, line, col int, includeDecl bool) ([]Location, error) {
	raw, cache, err := c.docCall(ctx, path, line, col, "textDocument/references", func(uri string, pos lspPosition) any {
		return referenceParams{
			TextDocument: textDocumentIdentifier{URI: uri},
			Position:     pos,
			Context:      referenceContext{IncludeDeclaration: includeDecl},
		}
	})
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
	raw, _, err := c.docCall(ctx, path, line, col, "textDocument/hover", func(uri string, pos lspPosition) any {
		return textDocumentPositionParams{TextDocument: textDocumentIdentifier{URI: uri}, Position: pos}
	})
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
		return s.call(callCtx, "workspace/symbol", workspaceSymbolParams{Query: query}, &raw)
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
	absPath, pos, cache, err := c.preparePosition(path, line, col)
	if err != nil {
		return nil, err
	}
	uri := pathToURI(absPath)
	var raw json.RawMessage
	err = c.callWithRetry(ctx, func(callCtx context.Context, s *session) error {
		if err := s.ensureOpened(callCtx, absPath, cache); err != nil {
			return err
		}
		if s.supportsPR {
			var prepRaw json.RawMessage
			if err := s.call(callCtx, "textDocument/prepareRename", textDocumentPositionParams{
				TextDocument: textDocumentIdentifier{URI: uri},
				Position:     pos,
			}, &prepRaw); err != nil {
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
		return s.call(callCtx, "textDocument/rename", renameParams{
			TextDocument: textDocumentIdentifier{URI: uri},
			Position:     pos,
			NewName:      newName,
		}, &raw)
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

func (c *Client) docCall(ctx context.Context, path string, line, col int, method string, paramsFn func(string, lspPosition) any) (json.RawMessage, *lineCache, error) {
	absPath, pos, cache, err := c.preparePosition(path, line, col)
	if err != nil {
		return nil, nil, err
	}
	uri := pathToURI(absPath)
	var raw json.RawMessage
	err = c.callWithRetry(ctx, func(callCtx context.Context, s *session) error {
		if err := s.ensureOpened(callCtx, absPath, cache); err != nil {
			return err
		}
		return s.call(callCtx, method, paramsFn(uri, pos), &raw)
	})
	if err != nil {
		return nil, nil, err
	}
	return raw, cache, nil
}

func (c *Client) preparePosition(path string, line, col int) (string, lspPosition, *lineCache, error) {
	absPath := resolvePath(c.cfg.Root, path)
	cache := newLineCache()
	pos, err := cache.toLSPPosition(absPath, line, col)
	if err != nil {
		return "", lspPosition{}, nil, err
	}
	return absPath, pos, cache, nil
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
	for {
		s, err := c.ensureSession(ctx)
		if err != nil {
			return err
		}
		callCtx, cancel := c.callContext(ctx)
		err = fn(callCtx, s)
		cancel()
		if err == nil {
			return nil
		}
		if mapped := mapCallError(err); mapped != nil {
			return mapped
		}
		if !c.handleCrash(s) {
			return clientError("server_crashed", err.Error())
		}
	}
}

func mapCallError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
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
		c.sess.stop(false)
		c.sess = nil
		if c.restarts >= 1 {
			c.crashed = true
			return nil, clientError("server_crashed", "language server exited twice")
		}
		c.restarts++
	}
	for {
		initCtx, cancel := c.callContext(ctx)
		s, err := startSession(initCtx, c.cfg)
		cancel()
		if err == nil {
			c.sess = s
			return s, nil
		}
		if mapped := mapCallError(err); mapped != nil {
			return nil, mapped
		}
		if c.restarts >= 1 {
			c.crashed = true
			return nil, clientError("server_crashed", err.Error())
		}
		c.restarts++
	}
}

func (c *Client) handleCrash(s *session) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	if c.sess == s {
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
