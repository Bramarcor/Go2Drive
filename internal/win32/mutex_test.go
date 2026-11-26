//go:build windows

package win32

import (
	"errors"
	"fmt"
	"os"
	"testing"
)

func TestAcquireSingleInstanceMutex(t *testing.T) {
	mutexName := fmt.Sprintf(`Local\Go2DriveTestMutex_%d`, os.Getpid())

	first, err := AcquireSingleInstanceMutex(mutexName)
	if err != nil {
		t.Fatalf("first AcquireSingleInstanceMutex failed: %v", err)
	}
	defer func() {
		_ = first.Release()
	}()

	second, err := AcquireSingleInstanceMutex(mutexName)
	if !errors.Is(err, ErrAlreadyRunning) {
		if second != nil {
			_ = second.Release()
		}
		t.Fatalf("expected ErrAlreadyRunning, got err=%v", err)
	}

	if err := first.Release(); err != nil {
		t.Fatalf("Release failed: %v", err)
	}

	reacquired, err := AcquireSingleInstanceMutex(mutexName)
	if err != nil {
		t.Fatalf("reacquire after Release failed: %v", err)
	}
	if err := reacquired.Release(); err != nil {
		t.Fatalf("second Release failed: %v", err)
	}
}
