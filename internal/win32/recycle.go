//go:build windows

package win32

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// SHFILEOPSTRUCT for SHFileOperationW.
// See: https://learn.microsoft.com/en-us/windows/win32/api/shellapi/ns-shellapi-shfileopstructw
type shFileOpStruct struct {
	Hwnd                  uintptr
	Func                  uint32
	From                  *uint16
	To                    *uint16
	Flags                 uint16
	AnyOperationsAborted  int32
	NameMappings          uintptr
	ProgressTitle         *uint16
}

const (
	foDelete          = 0x0003
	fofAllowUndo      = 0x0040
	fofNoConfirmation = 0x0010
	fofSilent         = 0x0004
	fofNoErrorUI      = 0x0400
)

var (
	shell32              = windows.NewLazySystemDLL("shell32.dll")
	procSHFileOperationW = shell32.NewProc("SHFileOperationW")
)

// TrashFile sends a file to the Windows Recycle Bin using SHFileOperationW
// with FO_DELETE + FOF_ALLOWUNDO + FOF_NOCONFIRMATION per SPEC.md §5.7.
func TrashFile(path string) error {
	// SHFileOperationW requires double-null terminated from/to paths.
	fromPath, err := windows.UTF16FromString(path)
	if err != nil {
		return fmt.Errorf("encode path for recycle bin: %w", err)
	}
	// Append extra null terminator (double-null).
	fromPath = append(fromPath, 0)

	op := shFileOpStruct{
		Func:  foDelete,
		From:  &fromPath[0],
		Flags: fofAllowUndo | fofNoConfirmation | fofSilent | fofNoErrorUI,
	}

	ret, _, _ := procSHFileOperationW.Call(uintptr(unsafe.Pointer(&op)))
	if ret != 0 {
		return fmt.Errorf("SHFileOperationW returned error code %d", ret)
	}
	return nil
}
