package env_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LiCHT-77/starcell/internal/env"
	"github.com/LiCHT-77/starcell/internal/layerfs"
	"github.com/LiCHT-77/starcell/internal/runner"
)

// The real runner needs Linux and crun, which scripts/test-linux.sh covers end
// to end. These tests pin the manager's own behaviour, so they record what the
// runner was handed instead of running anything.
type recordingRunner struct {
	spec runner.Spec
	cmd  runner.Command
}

func (*recordingRunner) Name() string { return "recording" }

func (*recordingRunner) Isolation() runner.Isolation { return runner.Isolation{} }

func (r *recordingRunner) Run(_ context.Context, spec runner.Spec, cmd runner.Command) (runner.Result, error) {
	r.spec = spec
	r.cmd = cmd
	return runner.Result{ExitCode: 0, Stdout: "ok\n"}, nil
}

func readFile(m *env.Manager, id, guest string) ([]byte, error) {
	f, err := m.Open(id, guest)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func writeFile(m *env.Manager, id, guest, content string) error {
	return m.WriteFile(id, guest, strings.NewReader(content))
}

func newManager(t *testing.T) (*env.Manager, *recordingRunner, string) {
	t.Helper()
	run := &recordingRunner{}
	m, root := newManagerWith(t, run)
	return m, run, root
}

func newManagerWith(t *testing.T, run runner.Runner) (*env.Manager, string) {
	return newManagerWithPolicy(t, run, env.DefaultPolicy())
}

func newManagerWithPolicy(t *testing.T, run runner.Runner, policy env.Policy) (*env.Manager, string) {
	return newManagerWithFS(t, layerfs.Copy{}, run, policy)
}

// newRoot seeds a state directory with one image, which is all an environment
// needs to exist.
func newRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	image := filepath.Join(root, "images", "base")
	if err := os.MkdirAll(filepath.Join(image, "workspace"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(image, "workspace", "README"), []byte("from image\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func newManagerWithFS(t *testing.T, fs layerfs.FS, run runner.Runner, policy env.Policy) (*env.Manager, string) {
	t.Helper()
	root := newRoot(t)
	m, err := env.NewManager(root, fs, run, policy)
	if err != nil {
		t.Fatal(err)
	}
	return m, root
}

func TestCreateSeedsImageAndIsolatesWrites(t *testing.T) {
	m, _, _ := newManager(t)
	a, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := readFile(m, a.ID, "/workspace/README"); err != nil || string(got) != "from image\n" {
		t.Fatalf("read seeded file: %q %v", got, err)
	}
	if err := writeFile(m, a.ID, "/workspace/only-a.txt", "a\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := readFile(m, b.ID, "/workspace/only-a.txt"); !errors.Is(err, env.ErrNotFound) {
		t.Fatalf("environment b sees a's write: %v", err)
	}
}

// An environment created without limits still gets the daemon's, so a request
// that omits them cannot produce an uncapped environment.
func TestCreateFillsTheLimitsTheRequestLeftOut(t *testing.T) {
	policy := env.Policy{Limits: runner.Limits{MemoryBytes: 1 << 30, CPUShares: 512, CPUPercent: 150, MaxPIDs: 256}}
	m, _ := newManagerWithPolicy(t, &recordingRunner{}, policy)

	filled, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if filled.Limits != policy.Limits {
		t.Fatalf("limits = %+v, want %+v", filled.Limits, policy.Limits)
	}
	asked, err := m.Create("base", runner.Limits{MemoryBytes: 64 << 20})
	if err != nil {
		t.Fatal(err)
	}
	want := runner.Limits{MemoryBytes: 64 << 20, CPUShares: 512, CPUPercent: 150, MaxPIDs: 256}
	if asked.Limits != want {
		t.Fatalf("limits = %+v, want %+v", asked.Limits, want)
	}
	negative, err := m.Create("base", runner.Limits{MemoryBytes: -1, CPUShares: -1, CPUPercent: -1, MaxPIDs: -1})
	if err != nil {
		t.Fatal(err)
	}
	if negative.Limits != policy.Limits {
		t.Fatalf("limits = %+v, want %+v", negative.Limits, policy.Limits)
	}
}

// Metadata written before the policy existed carries no limits at all, and the
// command it runs still has to be capped.
func TestExecCapsAnEnvironmentWhoseMetadataHasNoLimits(t *testing.T) {
	policy := env.Policy{Limits: runner.Limits{MemoryBytes: 1 << 30, CPUShares: 512, CPUPercent: 150, MaxPIDs: 256}}
	run := &recordingRunner{}
	m, root := newManagerWithPolicy(t, run, policy)
	e, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	stale := `{"id":"` + e.ID + `","image":"base","lower":["images/base"],"limits":{},"createdAt":"2026-01-01T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(root, "environments", e.ID, "env.json"), []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := m.Exec(context.Background(), e.ID, runner.Command{Argv: []string{"true"}}, 0); err != nil {
		t.Fatal(err)
	}
	if run.spec.Limits != policy.Limits {
		t.Fatalf("limits = %+v, want %+v", run.spec.Limits, policy.Limits)
	}
}

func TestExecHandsTheEnvironmentRootAndLimitsToTheRunner(t *testing.T) {
	m, run, root := newManager(t)
	limits := runner.Limits{MemoryBytes: 1 << 30, CPUShares: 100, MaxPIDs: 128}
	e, err := m.Create("base", limits)
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.Exec(context.Background(), e.ID, runner.Command{Argv: []string{"pwd"}, Cwd: "/workspace"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Stdout != "ok\n" {
		t.Fatalf("result not returned: %+v", res)
	}
	if want := filepath.Join(root, "environments", e.ID, "upper"); run.spec.Root != want {
		t.Fatalf("root = %q, want %q", run.spec.Root, want)
	}
	if run.spec.ID != e.ID || run.spec.Limits != e.Limits {
		t.Fatalf("spec = %+v, want id=%s limits=%+v", run.spec, e.ID, e.Limits)
	}
	if run.cmd.Cwd != "/workspace" || run.cmd.Env["HOME"] != "/root" {
		t.Fatalf("command = %+v", run.cmd)
	}
}

func TestSnapshotForksTheWritableLayer(t *testing.T) {
	m, _, _ := newManager(t)
	e, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFile(m, e.ID, "/workspace/tool.txt", "installed\n"); err != nil {
		t.Fatal(err)
	}
	snap, err := m.Capture(e.ID)
	if err != nil {
		t.Fatal(err)
	}
	fork, err := m.Clone(snap.ID, runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := readFile(m, fork.ID, "/workspace/tool.txt"); err != nil || string(got) != "installed\n" {
		t.Fatalf("clone lost snapshot state: %q %v", got, err)
	}
	if err := writeFile(m, fork.ID, "/workspace/after-fork.txt", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := readFile(m, e.ID, "/workspace/after-fork.txt"); !errors.Is(err, env.ErrNotFound) {
		t.Fatalf("fork write leaked to parent: %v", err)
	}
	if fork.Parent != snap.ID {
		t.Fatalf("fork parent = %q, want %q", fork.Parent, snap.ID)
	}
}

// A clone has to start from what the environment looked like, deletions
// included, whatever the backend stores a snapshot as.
func TestCloneKeepsWhatTheEnvironmentDeleted(t *testing.T) {
	m, _, _ := newManager(t)
	e, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RemoveFile(e.ID, "/workspace/README"); err != nil {
		t.Fatal(err)
	}
	snap, err := m.Capture(e.ID)
	if err != nil {
		t.Fatal(err)
	}
	fork, err := m.Clone(snap.ID, runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := readFile(m, fork.ID, "/workspace/README"); !errors.Is(err, env.ErrNotFound) {
		t.Fatalf("the deleted file came back in the clone: %q %v", got, err)
	}
}

func TestFilePathsCannotEscape(t *testing.T) {
	m, _, _ := newManager(t)
	e, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readFile(m, e.ID, "/../../../etc/hosts"); !errors.Is(err, env.ErrNotFound) {
		t.Fatalf("path escape not confined: %v", err)
	}
	if _, err := m.Get("../../etc"); !errors.Is(err, env.ErrInvalid) {
		t.Fatalf("id traversal accepted: %v", err)
	}
}
