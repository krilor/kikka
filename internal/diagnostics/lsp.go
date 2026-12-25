package diagnostics

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const maxLSPMessageSize = 16 << 20

type publication struct {
	URI         string       `json:"uri"`
	Version     *int         `json:"version,omitempty"`
	Diagnostics []diagnostic `json:"diagnostics"`
}

type diagnostic struct {
	Range    lspRange `json:"range"`
	Severity int      `json:"severity,omitempty"`
	Source   string   `json:"source,omitempty"`
	Message  string   `json:"message"`
}

type lspRange struct {
	Start lspPosition `json:"start"`
	End   lspPosition `json:"end"`
}

type lspPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type lspClient struct {
	conn      net.Conn
	cmd       *exec.Cmd
	tmpDir    string
	updates   chan publication
	closed    chan struct{}
	closeOnce sync.Once
	stateOnce sync.Once
	writeMu   sync.Mutex
	pendingMu sync.Mutex
	pending   map[string]chan rpcReply
	nextID    atomic.Int64
	waitDone  chan struct{}
}

type rpcReply struct {
	result json.RawMessage
	err    *rpcError
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcError       `json:"error"`
}

// startLSP starts gopls on a private Unix socket and completes the LSP
// initialize handshake. ctx bounds startup only; the returned client owns the
// process independently of ctx.
func startLSP(ctx context.Context, executable, root string) (*lspClient, error) {
	tmpDir, err := os.MkdirTemp("", "kikka-lsp-")
	if err != nil {
		return nil, fmt.Errorf("create gopls socket directory: %w", err)
	}
	socketPath := filepath.Join(tmpDir, "s")
	root, err = filepath.Abs(root)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("resolve workspace root: %w", err)
	}

	cmd := exec.Command(executable, "-listen", "unix;"+socketPath, "serve")
	cmd.Dir = root
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("start gopls: %w", err)
	}

	c := &lspClient{
		cmd: cmd, tmpDir: tmpDir, updates: make(chan publication, 128),
		closed: make(chan struct{}), pending: make(map[string]chan rpcReply),
		waitDone: make(chan struct{}),
	}
	go func() {
		_ = cmd.Wait()
		close(c.waitDone)
	}()

	var conn net.Conn
	dialer := net.Dialer{}
	for {
		if err := ctx.Err(); err != nil {
			c.close()
			return nil, fmt.Errorf("connect to gopls: %w", err)
		}
		conn, err = dialer.DialContext(ctx, "unix", socketPath)
		if err == nil {
			break
		}
		select {
		case <-c.waitDone:
			c.close()
			return nil, fmt.Errorf("gopls exited before opening its socket: %w", err)
		case <-ctx.Done():
			c.close()
			return nil, fmt.Errorf("connect to gopls: %w", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	c.conn = conn
	go c.readLoop()

	rootURI := fileURI(root)
	params := map[string]any{
		"processId": os.Getpid(),
		// These are completed shell edits, not keystrokes. Avoid gopls's
		// preliminary parse/typecheck publication before full diagnostics.
		"initializationOptions": map[string]string{"diagnosticsDelay": "0s"},
		"rootUri":               rootURI,
		"workspaceFolders": []map[string]string{{
			"uri": rootURI, "name": filepath.Base(root),
		}},
		"capabilities": map[string]any{
			"general": map[string]any{"positionEncodings": []string{"utf-16"}},
			"textDocument": map[string]any{
				"publishDiagnostics": map[string]bool{"versionSupport": true},
			},
		},
	}
	if _, err := c.request(ctx, "initialize", params); err != nil {
		c.close()
		return nil, fmt.Errorf("initialize gopls: %w", err)
	}
	if err := c.notify(ctx, "initialized", map[string]any{}); err != nil {
		c.close()
		return nil, fmt.Errorf("notify gopls that initialization completed: %w", err)
	}
	return c, nil
}

// fileURI converts a filesystem path to an absolute file URI.
func fileURI(path string) string {
	absolute, err := filepath.Abs(path)
	if err == nil {
		path = absolute
	}
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
}

func (c *lspClient) notify(ctx context.Context, method string, params any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.isClosed() {
		return errors.New("gopls connection is closed")
	}
	return c.writeMessage(ctx, map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (c *lspClient) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	idJSON, _ := json.Marshal(id)
	key := string(idJSON)
	ch := make(chan rpcReply, 1)
	c.pendingMu.Lock()
	if c.isClosed() {
		c.pendingMu.Unlock()
		return nil, errors.New("gopls connection is closed")
	}
	c.pending[key] = ch
	c.pendingMu.Unlock()
	if err := c.writeMessage(ctx, map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		c.removePending(key)
		return nil, err
	}
	select {
	case reply := <-ch:
		if reply.err != nil {
			return nil, fmt.Errorf("LSP error %d: %s", reply.err.Code, reply.err.Message)
		}
		return reply.result, nil
	case <-ctx.Done():
		c.removePending(key)
		return nil, ctx.Err()
	case <-c.closed:
		c.removePending(key)
		return nil, errors.New("gopls connection closed during request")
	}
}

func (c *lspClient) writeMessage(ctx context.Context, message any) error {
	body, err := json.Marshal(message)
	if err != nil {
		return err
	}
	frame := fmt.Appendf(nil, "Content-Length: %d\r\n\r\n", len(body))
	frame = append(frame, body...)
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.isClosed() {
		return errors.New("gopls connection is closed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	if err := c.conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	for len(frame) > 0 {
		n, err := c.conn.Write(frame)
		if err != nil {
			// A partial frame makes the stream unusable.
			c.stateOnce.Do(func() { close(c.closed) })
			_ = c.conn.Close()
			return fmt.Errorf("write LSP message: %w", err)
		}
		frame = frame[n:]
	}
	return nil
}

func (c *lspClient) readLoop() {
	defer func() {
		c.stateOnce.Do(func() {
			close(c.closed)
			_ = c.conn.Close()
		})
		close(c.updates)
	}()
	reader := bufio.NewReader(c.conn)
	for {
		body, err := readLSPFrame(reader)
		if err != nil {
			return
		}
		var message rpcMessage
		if json.Unmarshal(body, &message) != nil || message.JSONRPC != "2.0" {
			return
		}
		if message.Method != "" {
			if len(message.ID) != 0 {
				c.handleServerRequest(message)
			} else {
				c.handleNotification(message)
			}
			continue
		}
		if len(message.ID) != 0 {
			c.pendingMu.Lock()
			ch := c.pending[string(message.ID)]
			delete(c.pending, string(message.ID))
			c.pendingMu.Unlock()
			if ch != nil {
				ch <- rpcReply{result: message.Result, err: message.Error}
			}
		}
	}
}

func readLSPFrame(reader *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			break
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			return nil, fmt.Errorf("malformed LSP header %q", line)
		}
		if strings.EqualFold(strings.TrimSpace(name), "Content-Length") {
			length, err = strconv.Atoi(strings.TrimSpace(value))
			if err != nil || length < 0 || length > maxLSPMessageSize {
				return nil, fmt.Errorf("invalid LSP content length %q", value)
			}
		}
	}
	if length < 0 {
		return nil, errors.New("missing LSP Content-Length")
	}
	body := make([]byte, length)
	_, err := io.ReadFull(reader, body)
	return body, err
}

func (c *lspClient) handleNotification(message rpcMessage) {
	if message.Method != "textDocument/publishDiagnostics" {
		return
	}
	var publication publication
	if json.Unmarshal(message.Params, &publication) != nil {
		return
	}
	select {
	case c.updates <- publication:
	case <-c.closed:
	}
}

func (c *lspClient) handleServerRequest(message rpcMessage) {
	var result any
	var rpcErr *rpcError
	switch message.Method {
	case "workspace/configuration":
		var params struct {
			Items []json.RawMessage `json:"items"`
		}
		_ = json.Unmarshal(message.Params, &params)
		result = make([]any, len(params.Items))
	case "workspace/applyEdit":
		result = map[string]any{"applied": false, "failureReason": "client does not apply workspace edits"}
	case "client/registerCapability", "client/unregisterCapability", "window/workDoneProgress/create":
		result = nil
	default:
		rpcErr = &rpcError{Code: -32601, Message: "method not found: " + message.Method}
	}
	response := map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(message.ID)}
	if rpcErr != nil {
		response["error"] = rpcErr
	} else {
		response["result"] = result
	}
	ctx, cancel := context.WithTimeout(context.Background(), feedbackTimeout)
	defer cancel()
	_ = c.writeMessage(ctx, response)
}

func (c *lspClient) isClosed() bool {
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}

func (c *lspClient) removePending(key string) {
	c.pendingMu.Lock()
	delete(c.pending, key)
	c.pendingMu.Unlock()
}

// close terminates and reaps gopls, closes the transport, and removes its
// private socket directory. It is safe to call more than once.
func (c *lspClient) close() {
	c.closeOnce.Do(func() {
		c.stateOnce.Do(func() { close(c.closed) })
		if c.conn != nil {
			_ = c.conn.Close()
		}
		if c.cmd != nil && c.cmd.Process != nil {
			// Kill Go subprocesses as well, but avoid signaling a process
			// group whose leader has already been reaped.
			select {
			case <-c.waitDone:
			default:
				_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
			}
			<-c.waitDone
		}
		_ = os.RemoveAll(c.tmpDir)
	})
}
