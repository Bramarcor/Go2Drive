//go:build windows

package win32

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var procMessageBoxW = user32DLL.NewProc("MessageBoxW")

const (
	mbOK            = 0x00000000
	mbYesNo         = 0x00000004
	mbIconQuestion  = 0x00000020
	mbIconInfo      = 0x00000040
	mbSetForeground = 0x00010000
	mbTopMost       = 0x00040000
	idYes           = 6
)

// Confirm shows a native Yes/No message box and reports whether the user chose
// "Yes". It is used by the uninstaller to offer deleting %LOCALAPPDATA%\Go2Drive.
func Confirm(title, text string) bool {
	titlePtr, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return false
	}
	textPtr, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return false
	}
	ret, _, _ := procMessageBoxW.Call(
		0,
		uintptr(unsafe.Pointer(textPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		uintptr(mbYesNo|mbIconQuestion|mbSetForeground|mbTopMost),
	)
	return ret == idYes
}

// Info shows a native informational message box.
func Info(title, text string) error {
	titlePtr, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return err
	}
	textPtr, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return err
	}
	if _, _, callErr := procMessageBoxW.Call(
		0,
		uintptr(unsafe.Pointer(textPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		uintptr(mbOK|mbIconInfo|mbSetForeground|mbTopMost),
	); callErr != nil && callErr != windows.ERROR_SUCCESS {
		return callErr
	}
	return nil
}
