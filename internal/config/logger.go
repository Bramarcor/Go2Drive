package config

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
)

const (
	maxLogSizeBytes = 5 * 1024 * 1024 // 5 MB per SPEC.md §6
	maxLogBackups   = 2
)

// RotatingWriter is a size-based rotating file writer (5 MB, 2 backups).
type RotatingWriter struct {
	mu      sync.Mutex
	path    string
	maxSize int64
	backups int
	file    *os.File
	size    int64
}

// NewRotatingWriter opens path for appending and rotates when maxLogSizeBytes is exceeded.
func NewRotatingWriter(path string) (*RotatingWriter, error) {
	w := &RotatingWriter{
		path:    path,
		maxSize: maxLogSizeBytes,
		backups: maxLogBackups,
	}
	if err := w.openExistingOrNew(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *RotatingWriter) openExistingOrNew() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open log file %q: %w", w.path, err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("stat log file %q: %w", w.path, err)
	}
	w.file = f
	w.size = info.Size()
	return nil
}

// Write implements io.Writer, rotating the log file if writing p exceeds maxSize.
func (w *RotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.file == nil {
		if err := w.openExistingOrNew(); err != nil {
			return 0, err
		}
	}
	if w.size+int64(len(p)) > w.maxSize && w.size > 0 {
		if err := w.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *RotatingWriter) rotate() error {
	if err := w.file.Close(); err != nil {
		return fmt.Errorf("close log for rotation: %w", err)
	}
	w.file = nil

	for i := w.backups; i >= 1; i-- {
		dst := fmt.Sprintf("%s.%d", w.path, i)
		var src string
		if i == 1 {
			src = w.path
		} else {
			src = fmt.Sprintf("%s.%d", w.path, i-1)
		}
		if _, err := os.Stat(src); err == nil {
			_ = os.Remove(dst)
			if err := os.Rename(src, dst); err != nil {
				return fmt.Errorf("rotate log %q -> %q: %w", src, dst, err)
			}
		}
	}
	return w.openExistingOrNew()
}

// Close closes the underlying log file.
func (w *RotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

// NewLogger creates an slog.Logger writing to %LOCALAPPDATA%\Go2Drive\app.log.
func NewLogger(logPath string) (*slog.Logger, io.Closer, error) {
	rw, err := NewRotatingWriter(logPath)
	if err != nil {
		return nil, nil, err
	}
	handler := slog.NewTextHandler(rw, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})
	return slog.New(handler), rw, nil
}
