package fsroot_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/LiCHT-77/starcell/internal/fsroot"
)

func readFile(root, guest string) ([]byte, error) {
	f, _, err := fsroot.Open(root, guest)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func writeFile(root, guest, content string) error {
	_, err := fsroot.WriteFile(root, guest, strings.NewReader(content))
	return err
}

func newRoot(t *testing.T) (root, outside string) {
	t.Helper()
	base := t.TempDir()
	root = filepath.Join(base, "root")
	if err := os.MkdirAll(filepath.Join(root, "workspace"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside = filepath.Join(base, "outside")
	if err := os.WriteFile(outside, []byte("host\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return root, outside
}

func TestOperationsOnOrdinaryPaths(t *testing.T) {
	root, _ := newRoot(t)
	if err := writeFile(root, "/workspace/deep/app.ts", "const port = 3000;\n"); err != nil {
		t.Fatal(err)
	}
	if got, err := readFile(root, "/workspace/deep/app.ts"); err != nil || string(got) != "const port = 3000;\n" {
		t.Fatalf("read back: %q %v", got, err)
	}
	entries, err := fsroot.ReadDir(root, "/workspace")
	if err != nil || len(entries) != 1 || entries[0].Name() != "deep" {
		t.Fatalf("list: %v %v", entries, err)
	}
	if err := fsroot.RemoveAll(root, "/workspace/deep"); err != nil {
		t.Fatal(err)
	}
	if _, err := readFile(root, "/workspace/deep/app.ts"); !os.IsNotExist(err) {
		t.Fatalf("still readable after remove: %v", err)
	}
}

// A process in the environment can put a FIFO or a device where the agent
// expects a file. Opening the FIFO would block the daemon until someone writes
// to it, so the file API only ever opens a regular file.
func TestSpecialFilesAreRefused(t *testing.T) {
	root, _ := newRoot(t)
	fifo := filepath.Join(root, "workspace", "pipe")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := readFile(root, "/workspace/pipe"); !errors.Is(err, syscall.EINVAL) {
		t.Fatalf("read a FIFO: %v", err)
	}
	if err := writeFile(root, "/workspace/pipe", "x"); !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENXIO) {
		t.Fatalf("wrote to a FIFO: %v", err)
	}
	if _, err := readFile(root, "/workspace"); !errors.Is(err, syscall.EINVAL) {
		t.Fatalf("read a directory: %v", err)
	}
}

// A process in the environment can grow a file past anything the caller is
// willing to hold in memory.
func TestReadStopsAtTheCap(t *testing.T) {
	root, _ := newRoot(t)
	sparse := func(size int64) {
		f, err := os.Create(filepath.Join(root, "workspace", "big"))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(size); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}

	sparse(fsroot.MaxFileBytes)
	got, err := readFile(root, "/workspace/big")
	if err != nil || len(got) != fsroot.MaxFileBytes {
		t.Fatalf("at the cap: %d bytes %v", len(got), err)
	}

	sparse(fsroot.MaxFileBytes + 1)
	if _, err := readFile(root, "/workspace/big"); !errors.Is(err, syscall.EFBIG) {
		t.Fatalf("one byte over the cap: %v", err)
	}
}

// A process in the environment can create any symlink it likes, including one
// whose target is an absolute path on the host.
func TestPathsOutOfTheRootAreNotReached(t *testing.T) {
	root, outside := newRoot(t)
	for name, target := range map[string]string{"link": outside, "up": "../../.."} {
		if err := os.Symlink(target, filepath.Join(root, "workspace", name)); err != nil {
			t.Fatal(err)
		}
	}

	if got, err := readFile(root, "/workspace/link"); err == nil {
		t.Errorf("read the host file through a symlink: %q", got)
	}
	if _, err := readFile(root, "/../../outside"); err == nil {
		t.Error("read escaped through ..")
	}
	writeFile(root, "/workspace/link", "overwritten")
	writeFile(root, "/workspace/up/escaped", "x")
	fsroot.RemoveAll(root, "/workspace/link")

	if host, err := os.ReadFile(outside); err != nil || string(host) != "host\n" {
		t.Errorf("the host file was written or removed: %q %v", host, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escaped")); err == nil {
		t.Error("write escaped through a relative symlink")
	}
}
