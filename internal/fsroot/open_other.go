//go:build !linux

package fsroot

import (
	"os"
	"path/filepath"
	"syscall"
)

// Only Linux has openat2, and starcelld runs there. This path exists for tests
// on other platforms, where a symlink anywhere in the path is refused instead
// of being resolved against the root.
func resolve(root, guest string) (string, error) {
	host := filepath.Join(root, relative(guest))
	for path := host; len(path) > len(root); path = filepath.Dir(path) {
		if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return "", &os.PathError{Op: "open", Path: guest, Err: syscall.ELOOP}
		}
	}
	return host, nil
}

func open(root, guest string, flags int, perm os.FileMode) (*os.File, error) {
	host, err := resolve(root, guest)
	if err != nil {
		return nil, err
	}
	return os.OpenFile(host, flags, perm)
}

func mkdirAll(root, guest string, perm os.FileMode) error {
	host, err := resolve(root, guest)
	if err != nil {
		return err
	}
	return os.MkdirAll(host, perm)
}

func RemoveAll(root, guest string) error {
	host, err := resolve(root, guest)
	if err != nil {
		return err
	}
	if host == root {
		return &os.PathError{Op: "remove", Path: guest, Err: syscall.EBUSY}
	}
	return os.RemoveAll(host)
}
