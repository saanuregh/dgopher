//go:build !windows

package export

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

// publishNoOverwrite atomically publishes src to dst without overwriting an
// existing file or symlink. On filesystems that do not allow hard links, it
// falls back to an O_EXCL copy rather than os.Rename.
func publishNoOverwrite(src, dst string) error {
	err := os.Link(src, dst)
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("export: %s already exists: %w", dst, err)
	}
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EOPNOTSUPP) ||
		errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EXDEV) {
		return copyNoOverwrite(src, dst)
	}
	return err
}

func copyNoOverwrite(src, dst string) (retErr error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("export: %s already exists: %w", dst, err)
		}
		return err
	}
	defer func() {
		if retErr != nil {
			os.Remove(dst)
		}
	}()
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
