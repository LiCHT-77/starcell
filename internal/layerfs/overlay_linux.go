//go:build linux

package layerfs

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"syscall"
)

func defaultFS() (FS, error) { return Overlay{}, nil }

func openOverlay() (FS, error) { return Overlay{}, nil }

type Overlay struct{}

func (Overlay) Name() string { return "overlay" }

func (Overlay) Materialize(l Layers) (string, error) {
	for _, dir := range []string{l.Upper, l.Work, l.Merged} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
	}
	mounted, err := isMounted(l.Merged)
	if err != nil {
		return "", err
	}
	if mounted {
		return l.Merged, nil
	}
	if len(l.Lower) == 0 {
		return "", fmt.Errorf("layerfs: overlay needs at least one lower layer")
	}
	top := make([]string, 0, len(l.Lower))
	for i := len(l.Lower) - 1; i >= 0; i-- {
		top = append(top, l.Lower[i])
	}
	opts := fmt.Sprintf("lowerdir=%s,upperdir=%s,workdir=%s", strings.Join(top, ":"), l.Upper, l.Work)
	if err := syscall.Mount("overlay", l.Merged, "overlay", 0, opts); err != nil {
		return "", fmt.Errorf("layerfs: mount overlay on %s: %w", l.Merged, err)
	}
	return l.Merged, nil
}

func (Overlay) Release(l Layers) error {
	mounted, err := isMounted(l.Merged)
	if err != nil || !mounted {
		return err
	}
	return syscall.Unmount(l.Merged, syscall.MNT_DETACH)
}

func (Overlay) Capture(l Layers, dst string) (bool, error) { return false, CopyTree(l.Upper, dst) }

func isMounted(dir string) (bool, error) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return false, err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		fields := strings.Fields(s.Text())
		if len(fields) > 4 && fields[4] == dir {
			return true, nil
		}
	}
	return false, s.Err()
}
