// Package fsroot performs file operations on paths that are resolved inside a
// root directory. A symlink inside the root resolves as if the root were the
// filesystem root, so nothing a process in the environment can create makes
// these operations touch the host.
package fsroot

import (
	"io"
	"os"
	"path"
	"strings"
	"syscall"
)

// MaxFileBytes caps the size of a file the API will hand out or accept.
const MaxFileBytes = 64 << 20

// Open returns the file at guest for reading, and its size. Only a regular file
// is opened: a FIFO or a device created inside the environment would otherwise
// block the daemon or feed it something that is not the file's content.
func Open(root, guest string) (*os.File, int64, error) {
	f, err := open(root, guest, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = &os.PathError{Op: "open", Path: guest, Err: syscall.EINVAL}
	}
	if err == nil && info.Size() > MaxFileBytes {
		err = &os.PathError{Op: "open", Path: guest, Err: syscall.EFBIG}
	}
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, info.Size(), nil
}

// WriteFile streams r into guest, so the content never sits in the daemon's
// memory. A stream that fails partway leaves the file partly written, the way a
// shell redirection does.
func WriteFile(root, guest string, r io.Reader) (int64, error) {
	if err := mkdirAll(root, path.Dir(clean(guest)), 0o755); err != nil {
		return 0, err
	}
	f, err := open(root, guest, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NONBLOCK, 0o644)
	if err != nil {
		return 0, err
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		f.Close()
		if err != nil {
			return 0, err
		}
		return 0, &os.PathError{Op: "write", Path: guest, Err: syscall.EINVAL}
	}
	n, err := io.Copy(f, r)
	if err != nil {
		f.Close()
		return n, err
	}
	return n, f.Close()
}

// ReadDir stats every entry before it returns, because an entry's own stat is
// only resolvable while the directory is still open.
func ReadDir(root, guest string) ([]os.FileInfo, error) {
	f, err := open(root, guest, os.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	out := make([]os.FileInfo, 0, len(entries))
	for _, entry := range entries {
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil, infoErr
		}
		out = append(out, info)
	}
	return out, err
}

func clean(guest string) string {
	return path.Clean("/" + guest)
}

func relative(guest string) string {
	rel := strings.TrimPrefix(clean(guest), "/")
	if rel == "" {
		return "."
	}
	return rel
}
