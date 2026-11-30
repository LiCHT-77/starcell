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
	// Capture writes the environment's filesystem to dst. complete reports
	// whether dst on its own reproduces the environment, which decides whether a
	// clone of it reads the environment's own lower layers underneath.
	Capture(l Layers, dst string) (complete bool, err error)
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

// The upper layer of this backend is the whole tree rather than a diff, so it
// carries no whiteout for a file the environment deleted. Reporting it complete
// is what keeps a clone from reading the deleted file back out of the image.
func (Copy) Capture(l Layers, dst string) (bool, error) { return true, CopyTree(l.Upper, dst) }

// CopyTree reproduces a layer: what overlay stores in it, including whiteout
// devices, opaque xattrs, ownership and the full mode bits, not only its files.
func CopyTree(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	links := map[uint64]string{}
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return copyNode(path, filepath.Join(dst, rel), info, links)
	})
}

func modeBits(m os.FileMode) os.FileMode {
	return m & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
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
