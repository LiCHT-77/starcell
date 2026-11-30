package layerfs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Layers is the on-disk shape of one environment's filesystem.
type Layers struct {
	StateDir string
	Lower    []string
	Upper    string
	Work     string
	Merged   string
}

type FS interface {
	Name() string
	Materialize(Layers) (root string, err error)
	Release(Layers) error
	Capture(l Layers, dst string) error
}

var ErrUnsupported = errors.New("layerfs: backend unsupported on this platform")

func Open(name string) (FS, error) {
	switch name {
	case "", "auto":
		return defaultFS()
	case "copy":
		return Copy{}, nil
	case "overlay":
		return openOverlay()
	}
	return nil, fmt.Errorf("layerfs: unknown backend %q", name)
}

type Copy struct{}

func (Copy) Name() string { return "copy" }

func (Copy) Materialize(l Layers) (string, error) {
	sentinel := filepath.Join(l.StateDir, ".materialized")
	if _, err := os.Stat(sentinel); err == nil {
		return l.Upper, nil
	}
	if err := os.MkdirAll(l.Upper, 0o755); err != nil {
		return "", err
	}
	for _, lower := range l.Lower {
		if err := CopyTree(lower, l.Upper); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(sentinel, nil, 0o644); err != nil {
		return "", err
	}
	return l.Upper, nil
}

func (Copy) Release(Layers) error { return nil }

func (Copy) Capture(l Layers, dst string) error { return CopyTree(l.Upper, dst) }

func CopyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, info.Mode().Perm())
		case info.Mode()&os.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
				return err
			}
			return os.Symlink(link, target)
		case info.Mode().IsRegular():
			return copyFile(path, target, info.Mode().Perm())
		}
		return nil
	})
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
