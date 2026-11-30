//go:build linux

package layerfs

import (
	"fmt"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"time"
)

func copyNode(src, dst string, info fs.FileInfo, links map[uint64]string) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("layerfs: no stat for %s", src)
	}
	if !info.IsDir() && st.Nlink > 1 {
		if first, seen := links[st.Ino]; seen {
			return os.Link(first, dst)
		}
		links[st.Ino] = dst
	}
	switch {
	case info.IsDir():
		if err := os.Mkdir(dst, 0o700); err != nil && !os.IsExist(err) {
			return err
		}
	case info.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
			return err
		}
		return os.Symlink(target, dst)
	case info.Mode().IsRegular():
		if err := copyFile(src, dst, 0o600); err != nil {
			return err
		}
	default:
		if err := syscall.Mknod(dst, st.Mode, int(st.Rdev)); err != nil {
			return &os.PathError{Op: "mknod", Path: dst, Err: err}
		}
	}
	if err := os.Lchown(dst, int(st.Uid), int(st.Gid)); err != nil {
		return err
	}
	if err := os.Chmod(dst, modeBits(info.Mode())); err != nil {
		return err
	}
	if err := copyXattrs(src, dst); err != nil {
		return err
	}
	if !info.IsDir() {
		mtime := time.Unix(st.Mtim.Sec, st.Mtim.Nsec)
		return os.Chtimes(dst, mtime, mtime)
	}
	return nil
}

func copyXattrs(src, dst string) error {
	size, err := syscall.Listxattr(src, nil)
	if err == syscall.ENOTSUP || err == syscall.EOPNOTSUPP {
		return nil
	}
	names := make([]byte, size)
	if err == nil {
		size, err = syscall.Listxattr(src, names)
	}
	if err != nil {
		return &os.PathError{Op: "listxattr", Path: src, Err: err}
	}
	for _, name := range strings.Split(string(names[:size]), "\x00") {
		if name == "" {
			continue
		}
		value, err := xattr(src, name)
		if err != nil {
			return err
		}
		if err := syscall.Setxattr(dst, name, value, 0); err != nil {
			return &os.PathError{Op: "setxattr " + name, Path: dst, Err: err}
		}
	}
	return nil
}

func xattr(path, name string) ([]byte, error) {
	size, err := syscall.Getxattr(path, name, nil)
	value := make([]byte, size)
	if err == nil {
		size, err = syscall.Getxattr(path, name, value)
	}
	if err != nil {
		return nil, &os.PathError{Op: "getxattr " + name, Path: path, Err: err}
	}
	return value[:size], nil
}
