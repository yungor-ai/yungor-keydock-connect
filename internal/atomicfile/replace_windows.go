//go:build windows

package atomicfile

import (
	"golang.org/x/sys/windows"
)

// A plain rename can leave a partially written destination after a crash, so
// MoveFileEx replaces the target atomically and flushes the directory entry.
func replace(old, new string) error {
	from, err := windows.UTF16PtrFromString(old)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(new)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
