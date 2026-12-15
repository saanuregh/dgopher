//go:build windows

package export

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// publishNoOverwrite atomically moves src to dst without overwriting an
// existing destination.
func publishNoOverwrite(src, dst string) error {
	srcPtr, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	dstPtr, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(srcPtr, dstPtr, 0); err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) || errors.Is(err, windows.ERROR_FILE_EXISTS) {
			return fmt.Errorf("export: %s already exists: %w (%w)", dst, os.ErrExist, err)
		}
		return err
	}
	return nil
}
