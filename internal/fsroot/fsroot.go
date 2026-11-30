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

// MaxFileBytes caps one file operation, because the whole file is held in
// memory before it reaches the caller.
const MaxFileBytes = 64 << 20

func ReadFile(root, guest string) ([]byte, error) {
	f, err := open(root, guest, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// Reads one byte past the cap rather than trusting a stat, which reports zero
	// for a /proc entry.
	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxFileBytes {
		return nil, &os.PathError{Op: "read", Path: guest, Err: syscall.EFBIG}
	}
	return data, nil
}

func WriteFile(root, guest string, data []byte) error {
	if err := mkdirAll(root, path.Dir(clean(guest)), 0o755); err != nil {
		return err
	}
	f, err := open(root, guest, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// ReadDir stats every entry before it returns, because an entry's own stat is
// only resolvable while the directory is still open.
func ReadDir(root, guest string) ([]os.FileInfo, error) {
	f, err := open(root, guest, os.O_RDONLY, 0)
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
