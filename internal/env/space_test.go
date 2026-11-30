package env_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/LiCHT-77/starcell/internal/env"
	"github.com/LiCHT-77/starcell/internal/layerfs"
	"github.com/LiCHT-77/starcell/internal/runner"
)

// writingRunner is the command the reserve exists for: it writes until someone
// stops it. It syncs so that the free space the daemon reads moves with it.
type writingRunner struct {
	written int
}

func (*writingRunner) Name() string { return "writing" }

func (*writingRunner) Isolation() runner.Isolation { return runner.Isolation{} }

func (r *writingRunner) Run(ctx context.Context, spec runner.Spec, _ runner.Command) (runner.Result, error) {
	f, err := os.Create(filepath.Join(spec.Root, "fill"))
	if err != nil {
		return runner.Result{}, err
	}
	defer f.Close()
	block := make([]byte, 1<<20)
	for r.written < 256<<20 {
		if ctx.Err() != nil {
			return runner.Result{}, ctx.Err()
		}
		n, err := f.Write(block)
		r.written += n
		if err != nil {
			return runner.Result{}, err
		}
		if err := f.Sync(); err != nil {
			return runner.Result{}, err
		}
		time.Sleep(10 * time.Millisecond)
	}
	return runner.Result{}, nil
}

// reserving builds a daemon whose reserve is headroom below what the test
// filesystem has free right now, so the reserve is reached by writing that much.
// A negative headroom puts it out of reserve from the start.
func reserving(t *testing.T, headroom int64, run runner.Runner) (*env.Manager, env.Environment) {
	t.Helper()
	root := newRoot(t)
	var fs syscall.Statfs_t
	if err := syscall.Statfs(root, &fs); err != nil {
		t.Fatal(err)
	}
	free := int64(fs.Bavail) * int64(fs.Bsize)
	if free <= headroom {
		t.Skipf("the test filesystem has %d bytes free, less than the %d this needs", free, headroom)
	}
	policy := env.DefaultPolicy()
	policy.DiskReserve = 0
	m, err := env.NewManager(root, layerfs.Copy{}, run, policy)
	if err != nil {
		t.Fatal(err)
	}
	e, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	// The reserve applies from here: the environment the test writes from has to
	// exist before the daemon is out of room.
	policy.DiskReserve = free - headroom
	if m, err = env.NewManager(root, layerfs.Copy{}, run, policy); err != nil {
		t.Fatal(err)
	}
	return m, e
}

// A command that writes without end has to be stopped before it spends what the
// other environments and the daemon's own metadata need.
func TestACommandThatEatsIntoTheReserveIsStopped(t *testing.T) {
	run := &writingRunner{}
	m, e := reserving(t, 8<<20, run)

	_, err := m.Exec(context.Background(), e.ID, runner.Command{Argv: []string{"fill"}}, 0)
	if !errors.Is(err, env.ErrNoSpace) {
		t.Fatalf("err = %v after %d bytes, want the reserve to have stopped it", err, run.written)
	}
	if run.written == 0 {
		t.Fatal("the command never ran")
	}
	t.Logf("stopped after %d MiB", run.written>>20)
}

// Once the reserve is gone, what writes is refused and what frees space is not.
func TestWorkThatWritesIsRefusedWhileTheReserveIsGone(t *testing.T) {
	run := &recordingRunner{}
	m, e := reserving(t, -1<<30, run)

	if _, err := m.Exec(context.Background(), e.ID, runner.Command{Argv: []string{"true"}}, 0); !errors.Is(err, env.ErrNoSpace) {
		t.Fatalf("exec err = %v, want it refused", err)
	}
	if run.cmd.Argv != nil {
		t.Fatalf("the command ran anyway: %+v", run.cmd)
	}
	if err := writeFile(m, e.ID, "/workspace/new.txt", "x"); !errors.Is(err, env.ErrNoSpace) {
		t.Fatalf("write err = %v, want it refused", err)
	}
	if _, err := m.Create("base", runner.Limits{}); !errors.Is(err, env.ErrNoSpace) {
		t.Fatalf("create err = %v, want it refused", err)
	}
	if _, err := readFile(m, e.ID, "/workspace/README"); err != nil {
		t.Fatalf("reading is not what fills a disk: %v", err)
	}
	if err := m.Destroy(e.ID); err != nil {
		t.Fatalf("destroying is how the space comes back: %v", err)
	}
}
