//go:build windows

package ipc

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"sync"
	"time"

	"github.com/Microsoft/go-winio"
	"go2drive/internal/win32"
)

const (
	// PipeName is the Windows Named Pipe endpoint for Go2Drive CLI <-> Daemon IPC.
	PipeName = `\\.\pipe\Go2DrivePipe`

	MsgOpenFile = "open_file"
	MsgCommand  = "command"

	CmdShowConfig = "CMD_SHOW_CONFIG"
	CmdQuit       = "CMD_QUIT"

	StatusACK   = "ACK"
	StatusError = "ERR"

	defaultDialTimeout    = 200 * time.Millisecond
	defaultCommandTimeout = 3 * time.Second
	defaultOpenTimeout    = 15 * time.Second
	startupWaitTimeout    = 5 * time.Second
	startupRetryInterval  = 100 * time.Millisecond
	maxMessageBytes       = 64 * 1024

	// PipeSecurityDescriptor restricts the pipe DACL to the owning user (OW),
	// local Administrators (BA) and SYSTEM (SY), with no inherited ACEs. The
	// pipe name is public knowledge, so anonymous or "Everyone" access would
	// allow another local account to inject file paths or quit the daemon.
	PipeSecurityDescriptor = "D:P(A;;GA;;;OW)(A;;GA;;;BA)(A;;GA;;;SY)"
)

// Message represents a single request sent over the Named Pipe.
type Message struct {
	Type    string `json:"type"`
	Path    string `json:"path,omitempty"`
	Command string `json:"command,omitempty"`
}

// Response represents the daemon's acknowledgement or error response.
type Response struct {
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

// RemoteError represents an explicit ERR response returned by a running daemon.
type RemoteError struct {
	Message string
}

func (e *RemoteError) Error() string {
	return e.Message
}

// Handlers defines the daemon-side callbacks invoked for incoming pipe requests.
type Handlers struct {
	OnOpenFile   func(path string) error
	OnShowConfig func()
	OnQuit       func()
}

// Server listens on a Windows Named Pipe and processes IPC requests sequentially per connection.
type Server struct {
	pipeName string
	handlers Handlers
	logger   *slog.Logger

	mu       sync.Mutex
	listener net.Listener
	closed   bool
	wg       sync.WaitGroup
}

// NewServer starts listening on pipeName and serving incoming IPC connections.
func NewServer(pipeName string, handlers Handlers, logger *slog.Logger) (*Server, error) {
	if pipeName == "" {
		pipeName = PipeName
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	ln, err := winio.ListenPipe(pipeName, &winio.PipeConfig{
		InputBufferSize:    4096,
		OutputBufferSize:   4096,
		SecurityDescriptor: PipeSecurityDescriptor,
	})
	if err != nil {
		return nil, fmt.Errorf("listen named pipe %q: %w", pipeName, err)
	}

	srv := &Server{
		pipeName: pipeName,
		handlers: handlers,
		logger:   logger,
		listener: ln,
	}
	srv.wg.Add(1)
	go srv.acceptLoop()
	return srv, nil
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed || errors.Is(err, net.ErrClosed) || errors.Is(err, winio.ErrPipeListenerClosed) {
				return
			}
			s.logger.Error("named pipe accept error", "error", err)
			continue
		}

		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			s.handleConn(c)
		}(conn)
	}
}

func (s *Server) handleConn(conn net.Conn) {
	defer func() {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			s.logger.Debug("close pipe connection", "error", err)
		}
	}()

	if err := conn.SetDeadline(time.Now().Add(defaultOpenTimeout)); err != nil {
		s.logger.Warn("set pipe deadline failed", "error", err)
	}

	reader := bufio.NewReader(io.LimitReader(conn, maxMessageBytes))
	line, err := reader.ReadBytes('\n')
	if err != nil && (!errors.Is(err, io.EOF) || len(line) == 0) {
		s.writeResponse(conn, Response{Status: StatusError, Error: fmt.Sprintf("read request: %v", err)})
		return
	}

	var msg Message
	if err := json.Unmarshal(line, &msg); err != nil {
		s.writeResponse(conn, Response{Status: StatusError, Error: fmt.Sprintf("invalid JSON: %v", err)})
		return
	}

	switch msg.Type {
	case MsgOpenFile:
		if msg.Path == "" {
			s.writeResponse(conn, Response{Status: StatusError, Error: "missing file path"})
			return
		}
		if s.handlers.OnOpenFile == nil {
			s.writeResponse(conn, Response{Status: StatusError, Error: "open_file handler not configured"})
			return
		}
		// ACK is sent strictly AFTER OnOpenFile opens/stages the source file.
		if err := s.handlers.OnOpenFile(msg.Path); err != nil {
			s.writeResponse(conn, Response{Status: StatusError, Error: err.Error()})
			return
		}
		s.writeResponse(conn, Response{Status: StatusACK})

	case MsgCommand:
		switch msg.Command {
		case CmdShowConfig:
			if s.handlers.OnShowConfig != nil {
				s.handlers.OnShowConfig()
			}
			s.writeResponse(conn, Response{Status: StatusACK})
		case CmdQuit:
			s.writeResponse(conn, Response{Status: StatusACK})
			if s.handlers.OnQuit != nil {
				go s.handlers.OnQuit()
			}
		default:
			s.writeResponse(conn, Response{Status: StatusError, Error: fmt.Sprintf("unknown command %q", msg.Command)})
		}

	default:
		s.writeResponse(conn, Response{Status: StatusError, Error: fmt.Sprintf("unknown message type %q", msg.Type)})
	}
}

func (s *Server) writeResponse(conn net.Conn, resp Response) {
	payload, err := json.Marshal(resp)
	if err != nil {
		s.logger.Error("marshal IPC response", "error", err)
		return
	}
	payload = append(payload, '\n')
	if _, err := conn.Write(payload); err != nil {
		s.logger.Warn("write IPC response failed", "error", err)
	}
}

// Close stops the Named Pipe listener and waits for active connection handlers.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	ln := s.listener
	s.mu.Unlock()

	var closeErr error
	if ln != nil {
		closeErr = ln.Close()
	}
	s.wg.Wait()
	return closeErr
}

// SendMessage dials pipeName, sends msg, and blocks until ACK or error response arrives.
func SendMessage(pipeName string, msg Message, dialTimeout, rwTimeout time.Duration) error {
	if pipeName == "" {
		pipeName = PipeName
	}
	conn, err := winio.DialPipe(pipeName, &dialTimeout)
	if err != nil {
		return err
	}
	defer func() {
		_ = conn.Close()
	}()

	if err := conn.SetDeadline(time.Now().Add(rwTimeout)); err != nil {
		return fmt.Errorf("set pipe deadline: %w", err)
	}

	payload, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal IPC message: %w", err)
	}
	payload = append(payload, '\n')

	if _, err := conn.Write(payload); err != nil {
		return fmt.Errorf("write IPC message: %w", err)
	}

	reader := bufio.NewReader(io.LimitReader(conn, maxMessageBytes))
	line, err := reader.ReadBytes('\n')
	if err != nil && (!errors.Is(err, io.EOF) || len(line) == 0) {
		return fmt.Errorf("read IPC ACK: %w", err)
	}

	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return fmt.Errorf("decode IPC response: %w", err)
	}
	if resp.Status != StatusACK {
		if resp.Error == "" {
			resp.Error = "daemon rejected request"
		}
		return &RemoteError{Message: resp.Error}
	}
	return nil
}

// SendCommand sends a control command (e.g. CMD_SHOW_CONFIG, CMD_QUIT) to the active daemon.
func SendCommand(command string) error {
	return SendMessage(PipeName, Message{
		Type:    MsgCommand,
		Command: command,
	}, defaultDialTimeout, defaultCommandTimeout)
}

// SendFileAndWaitAck sends path to the running Go2Drive daemon and blocks until ACK.
// If the daemon is not running, it spawns a minimized background daemon and retries for up to 5s.
func SendFileAndWaitAck(path string) error {
	return sendFileAndWaitAck(PipeName, path, func() error {
		return win32.LaunchDetachedSelf("--minimized")
	})
}

func sendFileAndWaitAck(pipeName, path string, launchDaemon func() error) error {
	if path == "" {
		return errors.New("file path is empty")
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve absolute path %q: %w", path, err)
	}

	msg := Message{
		Type: MsgOpenFile,
		Path: absPath,
	}

	err = SendMessage(pipeName, msg, defaultDialTimeout, defaultOpenTimeout)
	if err == nil {
		return nil
	}
	var remoteErr *RemoteError
	if errors.As(err, &remoteErr) {
		return err
	}

	if launchDaemon != nil {
		if launchErr := launchDaemon(); launchErr != nil {
			return fmt.Errorf("auto-start daemon after pipe failure (%v): %w", err, launchErr)
		}
	}

	deadline := time.Now().Add(startupWaitTimeout)
	var lastErr error = err
	for time.Now().Before(deadline) {
		time.Sleep(startupRetryInterval)
		retryErr := SendMessage(pipeName, msg, defaultDialTimeout, defaultOpenTimeout)
		if retryErr == nil {
			return nil
		}
		if errors.As(retryErr, &remoteErr) {
			return retryErr
		}
		lastErr = retryErr
	}

	return fmt.Errorf("timed out waiting for Go2Drive daemon pipe ACK: %w", lastErr)
}
