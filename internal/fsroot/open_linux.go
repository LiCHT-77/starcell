//go:build linux

package fsroot

import (
	"os"
	"path"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

const (
	sysOpenat2    = 437
	resolveInRoot = 0x10
)

func open(root, guest string, flags int, perm os.FileMode) (*os.File, error) {
	fd, err := openInRoot(root, relative(guest), flags, perm)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: guest, Err: err}
	}
	// The name has to resolve for os.File.ReadDir, which stats each entry
	// below it, and only the magic link keeps that inside the root.
	return os.NewFile(uintptr(fd), path.Join("/proc/self/fd", strconv.Itoa(fd))), nil
}

func mkdirAll(root, guest string, perm os.FileMode) error {
	parts := strings.Split(relative(guest), "/")
	for i, name := range parts {
		if name == "." {
			continue
		}
		parent, err := openInRoot(root, dirOrDot(strings.Join(parts[:i], "/")), os.O_RDONLY|syscall.O_DIRECTORY, 0)
		if err != nil {
			return &os.PathError{Op: "mkdir", Path: guest, Err: err}
		}
		err = syscall.Mkdirat(parent, name, uint32(perm.Perm()))
		syscall.Close(parent)
		if err != nil && err != syscall.EEXIST {
			return &os.PathError{Op: "mkdir", Path: guest, Err: err}
		}
	}
	return nil
}

func RemoveAll(root, guest string) error {
	rel := relative(guest)
	if rel == "." {
		return &os.PathError{Op: "remove", Path: guest, Err: syscall.EBUSY}
	}
	parent, err := openInRoot(root, dirOrDot(path.Dir(rel)), os.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		return &os.PathError{Op: "remove", Path: guest, Err: err}
	}
	defer syscall.Close(parent)
	return os.RemoveAll(path.Join("/proc/self/fd", strconv.Itoa(parent), path.Base(rel)))
}

// openInRoot resolves rel the way a process chrooted into root would see it, so
// a symlink to an absolute path lands inside root instead of on the host.
func openInRoot(root, rel string, flags int, perm os.FileMode) (int, error) {
	rootFd, err := syscall.Open(root, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	defer syscall.Close(rootFd)
	name, err := syscall.BytePtrFromString(rel)
	if err != nil {
		return -1, err
	}
	how := struct{ flags, mode, resolve uint64 }{flags: uint64(flags) | syscall.O_CLOEXEC, resolve: resolveInRoot}
	if flags&os.O_CREATE != 0 {
		how.mode = uint64(perm.Perm())
	}
	fd, _, errno := syscall.Syscall6(sysOpenat2, uintptr(rootFd), uintptr(unsafe.Pointer(name)),
		uintptr(unsafe.Pointer(&how)), unsafe.Sizeof(how), 0, 0)
	if errno != 0 {
		return -1, errno
	}
	return int(fd), nil
}

func dirOrDot(dir string) string {
	if dir == "" || dir == "/" {
		return "."
	}
	return dir
}
