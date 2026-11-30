package fsroot_test

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/LiCHT-77/starcell/internal/fsroot"
)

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
	if err := fsroot.WriteFile(root, "/workspace/deep/app.ts", []byte("const port = 3000;\n")); err != nil {
		t.Fatal(err)
	}
	if got, err := fsroot.ReadFile(root, "/workspace/deep/app.ts"); err != nil || string(got) != "const port = 3000;\n" {
		t.Fatalf("read back: %q %v", got, err)
	}
	entries, err := fsroot.ReadDir(root, "/workspace")
	if err != nil || len(entries) != 1 || entries[0].Name() != "deep" {
		t.Fatalf("list: %v %v", entries, err)
	}
	if err := fsroot.RemoveAll(root, "/workspace/deep"); err != nil {
		t.Fatal(err)
	}
	if _, err := fsroot.ReadFile(root, "/workspace/deep/app.ts"); !os.IsNotExist(err) {
		t.Fatalf("still readable after remove: %v", err)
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
	got, err := fsroot.ReadFile(root, "/workspace/big")
	if err != nil || len(got) != fsroot.MaxFileBytes {
		t.Fatalf("at the cap: %d bytes %v", len(got), err)
	}

	sparse(fsroot.MaxFileBytes + 1)
	if _, err := fsroot.ReadFile(root, "/workspace/big"); !errors.Is(err, syscall.EFBIG) {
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

	if got, err := fsroot.ReadFile(root, "/workspace/link"); err == nil {
		t.Errorf("read the host file through a symlink: %q", got)
	}
	if _, err := fsroot.ReadFile(root, "/../../outside"); err == nil {
		t.Error("read escaped through ..")
	}
	fsroot.WriteFile(root, "/workspace/link", []byte("overwritten"))
	fsroot.WriteFile(root, "/workspace/up/escaped", []byte("x"))
	fsroot.RemoveAll(root, "/workspace/link")

	if host, err := os.ReadFile(outside); err != nil || string(host) != "host\n" {
		t.Errorf("the host file was written or removed: %q %v", host, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escaped")); err == nil {
		t.Error("write escaped through a relative symlink")
	}
}
