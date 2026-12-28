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

// openedDoc is the server-side snapshot of a document. Fields are immutable
// after publish; syncDocument writes a new struct rather than mutating one
// in place, so concurrent readers never see a partially updated snapshot.
type openedDoc struct {
	text    string
	version int
	lines   []string
}

type session struct {
	cmd    *exec.Cmd
	conn   *jsonrpc2.Conn
	nextID atomic.Uint64

	writeMu sync.Mutex // serialize outbound JSON-RPC writes

	closeOnce sync.Once
	invalid   atomic.Bool

	docsMu sync.Mutex
	docs   map[string]*openedDoc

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
	s := &session{cmd: cmd, conn: conn, docs: make(map[string]*openedDoc)}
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
		s.invalidate()
		_ = s.cmd.Wait()
		return nil, err
	}
	if err := s.notify(initCtx, "initialized", struct{}{}); err != nil {
		s.invalidate()
		_ = s.cmd.Wait()
		return nil, err
	}
	s.supportsPR = supportsPrepareRename(initRes.Capabilities.RenameProvider)
	return s, nil
}

// writeOnce serializes outbound writes under writeMu. If ctx expires before
// the write completes, the session is invalidated (process killed, transport
// closed) so the stuck Write returns and later callers do not queue behind it.
func (s *session) writeOnce(ctx context.Context, do func(context.Context) error) error {
	done := make(chan error, 1)
	go func() {
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
		if ctx.Err() != nil || s.invalid.Load() {
			done <- ctx.Err()
			return
		}
		done <- do(ctx)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		s.invalidate()
		return ctx.Err()
	}
}

func (s *session) call(ctx context.Context, method string, params, result any) error {
	id := jsonrpc2.ID{Num: s.nextID.Add(1)}
	var waiter jsonrpc2.Waiter
	err := s.writeOnce(ctx, func(wctx context.Context) error {
		w, derr := s.conn.DispatchCall(wctx, method, params, jsonrpc2.PickID(id))
		waiter = w
		return derr
	})
	if err != nil {
		return err
	}
	err = waiter.Wait(ctx, result)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		cancelCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		_ = s.writeOnce(cancelCtx, func(c context.Context) error {
			return s.conn.Notify(c, "$/cancelRequest", map[string]uint64{"id": id.Num})
		})
	}
	return err
}

func (s *session) notify(ctx context.Context, method string, params any) error {
	return s.writeOnce(ctx, func(c context.Context) error {
		return s.conn.Notify(c, method, params)
	})
}

// syncDocument reconciles disk with the server's view of absPath and returns
// an immutable snapshot of what the server now holds for that path. A new
// openedDoc is published on every content change, so other callers already
// holding a reference continue to see the revision they were negotiated with.
func (s *session) syncDocument(ctx context.Context, absPath string) (*openedDoc, error) {
	data, err := os.ReadFile(absPath)
	if err != nil {
		return nil, clientError("server_error", err.Error())
	}
	text := string(data)
	s.docsMu.Lock()
	existing := s.docs[absPath]
	s.docsMu.Unlock()
	if existing != nil && existing.text == text {
		return existing, nil
	}
	uri, version := pathToURI(absPath), 1
	method, inner := "textDocument/didOpen", map[string]any{
		"uri": uri, "languageId": languageID(absPath), "version": version, "text": text,
	}
	params := map[string]any{"textDocument": inner}
	if existing != nil {
		version = existing.version + 1
		method = "textDocument/didChange"
		params = map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": version},
			"contentChanges": []map[string]any{{"text": text}},
		}
	}
	if err := s.notify(ctx, method, params); err != nil {
		return nil, err
	}
	doc := &openedDoc{text: text, version: version, lines: splitLines(text)}
	s.docsMu.Lock()
	s.docs[absPath] = doc
	s.docsMu.Unlock()
	return doc, nil
}

func (s *session) openedPaths() []string {
	s.docsMu.Lock()
	defer s.docsMu.Unlock()
	paths := make([]string, 0, len(s.docs))
	for p := range s.docs {
		paths = append(paths, p)
	}
	return paths
}

func (s *session) disconnected() bool {
	if s.invalid.Load() {
		return true
	}
	select {
	case <-s.conn.DisconnectNotify():
		return true
	default:
		return false
	}
}

// invalidate kills the child (releasing a synchronous Write blocked on
// stdin), closes the transport, and flags the session unusable for future
// callers. Safe to call concurrently and after a previous call.
func (s *session) invalidate() {
	s.closeOnce.Do(func() {
		s.invalid.Store(true)
		if s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
		}
		_ = s.conn.Close()
	})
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
	go func() { _ = s.cmd.Wait(); close(waited) }()

	select {
	case <-waited:
		_ = s.conn.Close()
	case <-time.After(time.Until(deadline)):
		s.invalidate()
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
