package layerfs_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/LiCHT-77/starcell/internal/layerfs"
)

func TestCopyTreeKeepsModeBitsAndLinks(t *testing.T) {
	src := t.TempDir()
	dst := filepath.Join(t.TempDir(), "captured")
	if err := os.Mkdir(filepath.Join(src, "shared"), os.ModeSticky|0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(src, "shared"), os.ModeSticky|0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "shared", "secret"), []byte("k\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hosts", filepath.Join(src, "hosts")); err != nil {
		t.Fatal(err)
	}

	if err := layerfs.CopyTree(src, dst); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"shared", "shared/secret"} {
		want, err := os.Stat(filepath.Join(src, name))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.Stat(filepath.Join(dst, name))
		if err != nil {
			t.Fatal(err)
		}
		if got.Mode() != want.Mode() {
			t.Errorf("%s mode = %v, want %v", name, got.Mode(), want.Mode())
		}
	}
	if target, err := os.Readlink(filepath.Join(dst, "hosts")); err != nil || target != "/etc/hosts" {
		t.Errorf("symlink = %q %v", target, err)
	}
}
