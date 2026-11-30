//go:build !linux

package layerfs

import (
	"io/fs"
	"os"
)

// Devices, xattrs and ownership need Linux; starcelld runs there and this path
// exists for tests on other platforms.
func copyNode(src, dst string, info fs.FileInfo, _ map[uint64]string) error {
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
		return nil
	}
	return os.Chmod(dst, modeBits(info.Mode()))
}
