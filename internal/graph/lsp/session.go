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

type session struct {
	cmd        *exec.Cmd
	conn       *jsonrpc2.Conn
	nextID     atomic.Uint64
	openedMu   sync.Mutex
	opened     map[string]bool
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
	s := &session{cmd: cmd, conn: conn, opened: make(map[string]bool)}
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
	if err := s.conn.Notify(initCtx, "initialized", struct{}{}); err != nil {
		s.stop(true)
		return nil, err
	}
	s.supportsPR = supportsPrepareRename(initRes.Capabilities.RenameProvider)
	return s, nil
}

func (s *session) call(ctx context.Context, method string, params, result any) error {
	id := jsonrpc2.ID{Num: s.nextID.Add(1)}
	waiter, err := s.conn.DispatchCall(ctx, method, params, jsonrpc2.PickID(id))
	if err != nil {
		return err
	}
	err = waiter.Wait(ctx, result)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		_ = s.conn.Notify(context.Background(), "$/cancelRequest", map[string]uint64{"id": id.Num})
	}
	return err
}

func (s *session) ensureOpened(ctx context.Context, absPath string, cache *lineCache) error {
	s.openedMu.Lock()
	defer s.openedMu.Unlock()
	if s.opened[absPath] {
		return nil
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return clientError("server_error", err.Error())
	}
	text := string(data)
	cache.files[absPath] = splitLines(text)
	err = s.conn.Notify(ctx, "textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri": pathToURI(absPath), "languageId": languageID(absPath), "version": 1, "text": text,
		},
	})
	if err != nil {
		return err
	}
	s.opened[absPath] = true
	return nil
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

func (s *session) shutdown() error {
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	var err error
	if !s.disconnected() {
		err = s.call(ctx, "shutdown", nil, nil)
		if exitErr := s.conn.Notify(ctx, "exit", nil); err == nil {
			err = exitErr
		}
	}
	select {
	case <-s.conn.DisconnectNotify():
		_ = s.conn.Close()
		_ = s.cmd.Wait()
	case <-time.After(1500 * time.Millisecond):
		s.stop(true)
		if err == nil {
			err = clientError("timeout", "server did not exit within timeout")
		}
	}
	if err != nil {
		var lspErr *Error
		if errors.As(err, &lspErr) {
			return err
		}
		return clientError("server_crashed", err.Error())
	}
	return nil
}
