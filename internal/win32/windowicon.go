//go:build windows

package win32

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32DLL            = windows.NewLazySystemDLL("user32.dll")
	procLoadImageW       = user32DLL.NewProc("LoadImageW")
	procSendMessageW     = user32DLL.NewProc("SendMessageW")
	procGetSystemMetrics = user32DLL.NewProc("GetSystemMetrics")
	procSHChangeNotify   = shell32DLL.NewProc("SHChangeNotify")
)

const (
	imageIcon      = 1
	lrLoadFromFile = 0x00000010

	wmSetIcon = 0x0080
	iconSmall = 0
	iconBig   = 1

	smCxIcon   = 11
	smCyIcon   = 12
	smCxSmIcon = 49
	smCySmIcon = 50

	shcneAssocChanged = 0x08000000
	shcnfIDList       = 0x0000
)

// ApplyWindowIcon sets both the big and the small window icon from an .ico
// file. Wails v3 only sends WM_SETICON/ICON_BIG, so the title bar (which uses
// ICON_SMALL) keeps the generic system icon unless it is set explicitly.
//
// The icons are loaded from disk on purpose: the API takes ownership and the
// window lives for the whole process lifetime, so they are never destroyed.
func ApplyWindowIcon(hwnd uintptr, iconPath string) error {
	if hwnd == 0 {
		return errors.New("invalid window handle")
	}
	if iconPath == "" {
		return errors.New("empty icon path")
	}

	big, err := loadIconFromFile(iconPath, getSystemMetrics(smCxIcon), getSystemMetrics(smCyIcon))
	if err != nil {
		return err
	}
	small, err := loadIconFromFile(iconPath, getSystemMetrics(smCxSmIcon), getSystemMetrics(smCySmIcon))
	if err != nil {
		return err
	}

	sendMessage(hwnd, wmSetIcon, iconBig, big)
	sendMessage(hwnd, wmSetIcon, iconSmall, small)
	return nil
}

// NotifyShellAssociationsChanged tells Explorer and Settings to drop their
// icon/association cache. Without it a freshly registered DefaultIcon is not
// repainted until the user signs out or restarts explorer.exe.
func NotifyShellAssociationsChanged() {
	_, _, _ = procSHChangeNotify.Call(shcneAssocChanged, shcnfIDList, 0, 0)
}

func loadIconFromFile(iconPath string, cx, cy int) (uintptr, error) {
	pathPtr, err := windows.UTF16PtrFromString(iconPath)
	if err != nil {
		return 0, fmt.Errorf("encode icon path: %w", err)
	}
	handle, _, callErr := procLoadImageW.Call(
		0,
		uintptr(unsafe.Pointer(pathPtr)),
		imageIcon,
		uintptr(cx),
		uintptr(cy),
		lrLoadFromFile,
	)
	if handle == 0 {
		return 0, fmt.Errorf("load icon %q at %dx%d: %w", iconPath, cx, cy, callErr)
	}
	return handle, nil
}

func getSystemMetrics(index int) int {
	value, _, _ := procGetSystemMetrics.Call(uintptr(index))
	return int(value)
}

func sendMessage(hwnd uintptr, msg, wParam, lParam uintptr) {
	_, _, _ = procSendMessageW.Call(hwnd, msg, wParam, lParam)
}
