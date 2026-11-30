package env_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LiCHT-77/asterism/internal/env"
	"github.com/LiCHT-77/asterism/internal/layerfs"
	"github.com/LiCHT-77/asterism/internal/runner"
)

func newManager(t *testing.T) (*env.Manager, string) {
	t.Helper()
	root := t.TempDir()
	image := filepath.Join(root, "images", "base")
	if err := os.MkdirAll(filepath.Join(image, "workspace"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(image, "workspace", "README"), []byte("from image\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := env.NewManager(root, layerfs.Copy{}, runner.Exec{})
	if err != nil {
		t.Fatal(err)
	}
	return m, root
}

func TestCreateSeedsImageAndIsolatesWrites(t *testing.T) {
	m, _ := newManager(t)
	a, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := m.ReadFile(a.ID, "/workspace/README"); err != nil || string(got) != "from image\n" {
		t.Fatalf("read seeded file: %q %v", got, err)
	}
	if err := m.WriteFile(a.ID, "/workspace/only-a.txt", []byte("a\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReadFile(b.ID, "/workspace/only-a.txt"); !errors.Is(err, env.ErrNotFound) {
		t.Fatalf("environment b sees a's write: %v", err)
	}
}

func TestExecRunsInEnvironmentAndSnapshotForks(t *testing.T) {
	m, _ := newManager(t)
	e, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.Exec(context.Background(), e.ID, runner.Command{
		Argv: []string{"/bin/sh", "-c", "echo installed > tool.txt && pwd"},
		Cwd:  "/workspace",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit=%d stderr=%q", res.ExitCode, res.Stderr)
	}
	if !strings.HasSuffix(strings.TrimSpace(res.Stdout), filepath.Join("environments", e.ID, "upper", "workspace")) {
		t.Fatalf("unexpected cwd: %q", res.Stdout)
	}

	snap, err := m.Capture(e.ID)
	if err != nil {
		t.Fatal(err)
	}
	fork, err := m.Clone(snap.ID, runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := m.ReadFile(fork.ID, "/workspace/tool.txt"); err != nil || string(got) != "installed\n" {
		t.Fatalf("clone lost snapshot state: %q %v", got, err)
	}
	if err := m.WriteFile(fork.ID, "/workspace/after-fork.txt", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReadFile(e.ID, "/workspace/after-fork.txt"); !errors.Is(err, env.ErrNotFound) {
		t.Fatalf("fork write leaked to parent: %v", err)
	}
	if fork.Parent != snap.ID {
		t.Fatalf("fork parent = %q, want %q", fork.Parent, snap.ID)
	}
}

func TestFilePathsCannotEscape(t *testing.T) {
	m, _ := newManager(t)
	e, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReadFile(e.ID, "/../../../etc/hosts"); !errors.Is(err, env.ErrNotFound) {
		t.Fatalf("path escape not confined: %v", err)
	}
	if _, err := m.Get("../../etc"); !errors.Is(err, env.ErrInvalid) {
		t.Fatalf("id traversal accepted: %v", err)
	}
}

func TestDestroyRemovesState(t *testing.T) {
	m, root := newManager(t)
	e, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Destroy(e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "environments", e.ID)); !os.IsNotExist(err) {
		t.Fatalf("environment directory survived destroy: %v", err)
	}
	if _, err := m.Get(e.ID); !errors.Is(err, env.ErrNotFound) {
		t.Fatalf("destroyed environment still readable: %v", err)
	}
}
