//go:build windows

package win32

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
)

// SingleInstanceMutexName is the global Windows Mutex name enforcing single daemon instance.
const SingleInstanceMutexName = `Global\Go2DriveSingleInstanceMutex`

// ErrAlreadyRunning indicates another Go2Drive daemon instance already holds the mutex.
var ErrAlreadyRunning = errors.New("another Go2Drive instance is already running")

// InstanceMutex holds an open Windows named mutex handle for the process lifetime.
type InstanceMutex struct {
	handle windows.Handle
}

// AcquireSingleInstanceMutex attempts to create/acquire the named Windows Mutex.
// Returns ErrAlreadyRunning if another instance already created it.
func AcquireSingleInstanceMutex(name string) (*InstanceMutex, error) {
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, fmt.Errorf("encode mutex name %q: %w", name, err)
	}

	handle, err := windows.CreateMutex(nil, false, namePtr)
	if err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			if handle != 0 {
				_ = windows.CloseHandle(handle)
			}
			return nil, ErrAlreadyRunning
		}
		return nil, fmt.Errorf("CreateMutex(%q): %w", name, err)
	}

	return &InstanceMutex{handle: handle}, nil
}

// Release closes the underlying Windows mutex handle.
func (m *InstanceMutex) Release() error {
	if m == nil || m.handle == 0 {
		return nil
	}
	handle := m.handle
	m.handle = 0
	if err := windows.CloseHandle(handle); err != nil {
		return fmt.Errorf("CloseHandle mutex: %w", err)
	}
	return nil
}
