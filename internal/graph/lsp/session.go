package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sourcegraph/jsonrpc2"
)

// openedDoc is the server-side snapshot of a document: what the server sees,
// not what is on disk. Position conversion must use lines from this snapshot
// so the server interprets offsets against the same text the client sent.
type openedDoc struct {
	text    string
	version int
	lines   []string
}

type session struct {
	cmd        *exec.Cmd
	conn       *jsonrpc2.Conn
	nextID     atomic.Uint64
	openedMu   sync.Mutex
	opened     map[string]*openedDoc
	supportsPR bool
}

type stdioStream struct {
	r io.ReadCloser
	w io.WriteCloser
}

func (s stdioStream) Read(p []byte) (int, error)  { return s.r.Read(p) }
func (s stdioStream) Write(p []byte) (int, error) { return s.w.Write(p) }
func (s stdioStream) Close() error                { return errors.Join(s.w.Close(), s.r.Close()) }

type discardHandler struct{}

func (discardHandler) Printf(string, ...any) {}
func (discardHandler) Handle(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request) {
	if !req.Notif {
		_ = conn.Reply(ctx, req.ID, nil)
	}
}

func startSession(initCtx context.Context, cfg Config) (*session, error) {
	cmd := exec.Command(cfg.Command[0], cfg.Command[1:]...)
	cmd.Dir, cmd.Stderr = cfg.Root, io.Discard
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	conn := jsonrpc2.NewConn(
		context.Background(),
		jsonrpc2.NewBufferedStream(stdioStream{r: stdout, w: stdin}, jsonrpc2.VSCodeObjectCodec{}),
		jsonrpc2.AsyncHandler(discardHandler{}),
		jsonrpc2.SetLogger(discardHandler{}),
	)
	s := &session{cmd: cmd, conn: conn, opened: make(map[string]*openedDoc)}
	rootURI := pathToURI(cfg.Root)
	var initRes struct {
		Capabilities struct {
			RenameProvider json.RawMessage `json:"renameProvider"`
		}
	}
	params := map[string]any{
		"processId":        os.Getpid(),
		"rootUri":          rootURI,
		"workspaceFolders": []map[string]string{{"uri": rootURI, "name": filepath.Base(cfg.Root)}},
		"capabilities": map[string]any{
			"general": map[string]any{"positionEncodings": []string{"utf-16"}},
			"textDocument": map[string]any{
				"hover":      map[string]any{"contentFormat": []string{"markdown", "plaintext"}},
				"definition": map[string]any{}, "references": map[string]any{},
				"rename": map[string]any{"prepareSupport": true},
			},
			"workspace": map[string]any{"symbol": map[string]any{}},
		},
	}
	if err := s.call(initCtx, "initialize", params, &initRes); err != nil {
		s.stop(true)
		return nil, err
	}
	if err := s.notify(initCtx, "initialized", struct{}{}); err != nil {
		s.stop(true)
		return nil, err
	}
	s.supportsPR = supportsPrepareRename(initRes.Capabilities.RenameProvider)
	return s, nil
}

// call dispatches a JSON-RPC request and waits for the response, honoring ctx
// for dispatch, response and cooperative cancellation. Because jsonrpc2 writes
// synchronously, dispatch runs on a helper goroutine so that ctx expiration
// returns promptly even if the server has stopped reading stdin.
func (s *session) call(ctx context.Context, method string, params, result any) error {
	id := jsonrpc2.ID{Num: s.nextID.Add(1)}
	type dispatch struct {
		w   jsonrpc2.Waiter
		err error
	}
	done := make(chan dispatch, 1)
	go func() {
		w, err := s.conn.DispatchCall(ctx, method, params, jsonrpc2.PickID(id))
		done <- dispatch{w, err}
	}()
	var waiter jsonrpc2.Waiter
	select {
	case r := <-done:
		if r.err != nil {
			return r.err
		}
		waiter = r.w
	case <-ctx.Done():
		return ctx.Err()
	}
	err := waiter.Wait(ctx, result)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		cancelCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		_ = s.notify(cancelCtx, "$/cancelRequest", map[string]uint64{"id": id.Num})
	}
	return err
}

// notify sends a JSON-RPC notification bounded by ctx. The write itself still
// blocks on stdin, so a leaked write goroutine may outlive the call when the
// server stops reading, but the caller returns on ctx expiry.
func (s *session) notify(ctx context.Context, method string, params any) error {
	done := make(chan error, 1)
	go func() { done <- s.conn.Notify(ctx, method, params) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// syncDocument reconciles the server's view of absPath with disk, returning the
// snapshot the server now holds. The first query opens the document; a later
// query whose content changed sends textDocument/didChange with a bumped
// version; equal content is a no-op.
func (s *session) syncDocument(ctx context.Context, absPath string) (*openedDoc, error) {
	data, err := os.ReadFile(absPath)
	if err != nil {
		return nil, clientError("server_error", err.Error())
	}
	text := string(data)

	s.openedMu.Lock()
	defer s.openedMu.Unlock()
	uri := pathToURI(absPath)
	if existing, ok := s.opened[absPath]; ok {
		if existing.text == text {
			return existing, nil
		}
		version := existing.version + 1
		err := s.notify(ctx, "textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": version},
			"contentChanges": []map[string]any{{"text": text}},
		})
		if err != nil {
			return nil, err
		}
		existing.text, existing.version, existing.lines = text, version, splitLines(text)
		return existing, nil
	}
	err = s.notify(ctx, "textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri": uri, "languageId": languageID(absPath), "version": 1, "text": text,
		},
	})
	if err != nil {
		return nil, err
	}
	doc := &openedDoc{text: text, version: 1, lines: splitLines(text)}
	s.opened[absPath] = doc
	return doc, nil
}

func (s *session) disconnected() bool {
	select {
	case <-s.conn.DisconnectNotify():
		return true
	default:
		return false
	}
}

func (s *session) stop(force bool) {
	if force && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	select {
	case <-s.conn.DisconnectNotify():
	case <-time.After(500 * time.Millisecond):
		if s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
		}
		_ = s.conn.Close()
		<-s.conn.DisconnectNotify()
	}
	_ = s.conn.Close()
	_ = s.cmd.Wait()
}

// shutdown terminates the server within one deadline. AC-6 caps Close at two
// seconds, so the handshake, transport close and process exit share a single
// budget; anything the server has not completed by then is killed and reaped.
func (s *session) shutdown() error {
	const budget = 1900 * time.Millisecond
	deadline := time.Now().Add(budget)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()

	var callErr error
	if !s.disconnected() {
		callErr = s.call(ctx, "shutdown", nil, nil)
		if err := s.notify(ctx, "exit", nil); callErr == nil {
			callErr = err
		}
	}

	waited := make(chan struct{})
	go func() {
		_ = s.cmd.Wait()
		close(waited)
	}()

	select {
	case <-waited:
		_ = s.conn.Close()
	case <-time.After(time.Until(deadline)):
		if s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
		}
		_ = s.conn.Close()
		<-waited
		if callErr == nil {
			callErr = clientError("timeout", "server did not exit within shutdown deadline")
		}
	}

	if callErr != nil {
		var lspErr *Error
		if errors.As(callErr, &lspErr) {
			return callErr
		}
		return clientError("server_crashed", callErr.Error())
	}
	return nil
}
