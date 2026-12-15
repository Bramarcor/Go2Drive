//go:build !windows

package update

import (
	"os"
	"path/filepath"
)

// DirWritable reports whether dir allows creating, writing and removing a
// file. It never attempts elevation; callers should fall back to a manual
// download when it returns false.
func DirWritable(dir string) bool {
	if dir == "" {
		return false
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	f, err := os.CreateTemp(dir, ".go2drive-write-test-*")
	if err != nil {
		return false
	}
	name := f.Name()
	if _, err := f.Write([]byte("test")); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return false
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return false
	}
	return os.Remove(name) == nil
}

// CanSelfUpdate reports whether the directory containing the running
// executable is writable, which is required for the in-place updater swap.
func CanSelfUpdate() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	return DirWritable(filepath.Dir(exe))
}
