//go:build windows

package ipc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func testPipeName(t *testing.T, suffix string) string {
	t.Helper()
	return fmt.Sprintf(`\\.\pipe\Go2DriveTest_%d_%s`, os.Getpid(), suffix)
}

func TestPipeOpenFileACKAfterHandler(t *testing.T) {
	pipeName := testPipeName(t, "ack")
	var handlerFinished atomic.Bool

	srv, err := NewServer(pipeName, Handlers{
		OnOpenFile: func(path string) error {
			time.Sleep(40 * time.Millisecond)
			if _, err := os.Stat(path); err != nil {
				return err
			}
			handlerFinished.Store(true)
			return nil
		},
	}, nil)
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	defer func() { _ = srv.Close() }()

	tmpFile := filepath.Join(t.TempDir(), "sample.docx")
	if err := os.WriteFile(tmpFile, []byte("hello"), 0o644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	if err := sendFileAndWaitAck(pipeName, tmpFile, nil); err != nil {
		t.Fatalf("sendFileAndWaitAck failed: %v", err)
	}
	if !handlerFinished.Load() {
		t.Fatal("client received ACK before OnOpenFile completed")
	}
}

func TestPipeRemoteErrorDoesNotAutoLaunch(t *testing.T) {
	pipeName := testPipeName(t, "remote_err")
	var launched atomic.Bool

	srv, err := NewServer(pipeName, Handlers{
		OnOpenFile: func(path string) error {
			return errors.New("locked by antivirus")
		},
	}, nil)
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	defer func() { _ = srv.Close() }()

	err = sendFileAndWaitAck(pipeName, `C:\dummy\file.docx`, func() error {
		launched.Store(true)
		return nil
	})
	if err == nil {
		t.Fatal("expected error from remote NACK")
	}
	var remoteErr *RemoteError
	if !errors.As(err, &remoteErr) {
		t.Fatalf("expected RemoteError, got %T: %v", err, err)
	}
	if launched.Load() {
		t.Fatal("daemon launcher must not be called when active daemon returned ERR")
	}
}

func TestPipeAutoLaunchAndRetry(t *testing.T) {
	pipeName := testPipeName(t, "autolaunch")
	var srv *Server
	var launched atomic.Bool

	tmpFile := filepath.Join(t.TempDir(), "report.xlsx")
	if err := os.WriteFile(tmpFile, []byte("data"), 0o644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	err := sendFileAndWaitAck(pipeName, tmpFile, func() error {
		launched.Store(true)
		go func() {
			time.Sleep(150 * time.Millisecond)
			var startErr error
			srv, startErr = NewServer(pipeName, Handlers{
				OnOpenFile: func(path string) error {
					return nil
				},
			}, nil)
			if startErr != nil {
				t.Errorf("delayed NewServer failed: %v", startErr)
			}
		}()
		return nil
	})
	if srv != nil {
		defer func() { _ = srv.Close() }()
	}
	if err != nil {
		t.Fatalf("sendFileAndWaitAck with delayed daemon failed: %v", err)
	}
	if !launched.Load() {
		t.Fatal("expected daemon launcher to be called")
	}
}

func TestPipeCommands(t *testing.T) {
	pipeName := testPipeName(t, "cmds")
	var shown, quit atomic.Bool

	srv, err := NewServer(pipeName, Handlers{
		OnShowConfig: func() { shown.Store(true) },
		OnQuit:       func() { quit.Store(true) },
	}, nil)
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	defer func() { _ = srv.Close() }()

	if err := SendMessage(pipeName, Message{Type: MsgCommand, Command: CmdShowConfig}, 200*time.Millisecond, 2*time.Second); err != nil {
		t.Fatalf("CMD_SHOW_CONFIG failed: %v", err)
	}
	if !shown.Load() {
		t.Fatal("OnShowConfig was not invoked")
	}

	if err := SendMessage(pipeName, Message{Type: MsgCommand, Command: CmdQuit}, 200*time.Millisecond, 2*time.Second); err != nil {
		t.Fatalf("CMD_QUIT failed: %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for !quit.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !quit.Load() {
		t.Fatal("OnQuit was not invoked")
	}
}
