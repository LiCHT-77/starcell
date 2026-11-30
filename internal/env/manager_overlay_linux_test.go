//go:build linux

package env_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LiCHT-77/starcell/internal/env"
	"github.com/LiCHT-77/starcell/internal/layerfs"
	"github.com/LiCHT-77/starcell/internal/runner"
)

func assertNoMount(t *testing.T, root, after string) {
	t.Helper()
	info, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(info), "\n") {
		if fields := strings.Fields(line); len(fields) > 4 && strings.HasPrefix(fields[4], root) {
			t.Fatalf("still mounted after %s: %s", after, fields[4])
		}
	}
}

// An environment is state, so one that is running nothing holds no mount.
func TestAnIdleEnvironmentHoldsNoMount(t *testing.T) {
	base := os.Getenv("STARCELL_TEST_ROOT")
	if base == "" {
		t.Skip("STARCELL_TEST_ROOT is unset")
	}
	root, err := os.MkdirTemp(base, "manager-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	if err := os.MkdirAll(filepath.Join(root, "images", "base", "workspace"), 0o755); err != nil {
		t.Fatal(err)
	}
	m, err := env.NewManager(root, layerfs.Overlay{}, &recordingRunner{}, env.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}

	e, err := m.Create("base", runner.Limits{})
	if errors.Is(err, os.ErrPermission) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	assertNoMount(t, root, "create")
	if err := m.WriteFile(e.ID, "/workspace/app.ts", []byte("x\n")); err != nil {
		t.Fatal(err)
	}
	assertNoMount(t, root, "a file write")
	if _, err := m.Exec(context.Background(), e.ID, runner.Command{Argv: []string{"true"}}, 0); err != nil {
		t.Fatal(err)
	}
	assertNoMount(t, root, "exec")
	if err := m.Destroy(e.ID); err != nil {
		t.Fatal(err)
	}
}
