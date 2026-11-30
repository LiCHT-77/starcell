package env_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/LiCHT-77/starcell/internal/env"
	"github.com/LiCHT-77/starcell/internal/layerfs"
	"github.com/LiCHT-77/starcell/internal/runner"
)

// blockingRunner holds the process inside Run until the test releases it or the
// command is cancelled, so a request can be made to arrive while another one is
// still running.
type blockingRunner struct {
	started chan string
	release chan struct{}
}

func newBlockingRunner() *blockingRunner {
	return &blockingRunner{started: make(chan string, 1), release: make(chan struct{})}
}

func (*blockingRunner) Name() string { return "blocking" }

func (*blockingRunner) Isolation() runner.Isolation { return runner.Isolation{} }

func (r *blockingRunner) Run(ctx context.Context, spec runner.Spec, _ runner.Command) (runner.Result, error) {
	r.started <- spec.Root
	select {
	case <-r.release:
	case <-ctx.Done():
		return runner.Result{}, ctx.Err()
	}
	if _, err := os.Stat(spec.Root); err != nil {
		return runner.Result{}, err
	}
	return runner.Result{}, nil
}

// A runaway command must not keep its environment alive: destroy interrupts it
// instead of waiting for it to end on its own.
func TestDestroyInterruptsARunningExec(t *testing.T) {
	run := newBlockingRunner()
	m, root := newManagerWith(t, run)
	e, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}

	execErr := make(chan error, 1)
	go func() {
		_, err := m.Exec(context.Background(), e.ID, runner.Command{Argv: []string{"sleep"}}, 0)
		execErr <- err
	}()
	<-run.started

	destroyed := make(chan error, 1)
	go func() { destroyed <- m.Destroy(e.ID) }()
	select {
	case err := <-destroyed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("destroy waited for a command that never ends")
	}
	if err := <-execErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("exec err = %v, want the command cancelled", err)
	}
	if _, err := os.Stat(filepath.Join(root, "environments", e.ID)); !os.IsNotExist(err) {
		t.Fatalf("environment directory left behind after destroy: %v", err)
	}
}

// The daemon runs a bounded number of commands at once: past the bound a
// command queues instead of adding another process tree to the host.
func TestCommandsBeyondTheBoundQueue(t *testing.T) {
	run := newBlockingRunner()
	m, _ := newManagerWithPolicy(t, run, env.Policy{MaxCommands: 1, ExecTimeout: time.Minute})
	e, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}

	go m.Exec(context.Background(), e.ID, runner.Command{Argv: []string{"sleep"}}, 0)
	<-run.started

	if _, err := m.Exec(context.Background(), e.ID, runner.Command{Argv: []string{"pwd"}}, 100*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the queued command to time out", err)
	}
	if len(run.started) != 0 {
		t.Fatal("the queued command reached the runner")
	}
	close(run.release)
}

// A command that outlives the policy's ceiling is stopped even when the request
// asked for longer, so no request leaves one running forever.
func TestThePolicyBoundsACommandTheRequestLeftUnbounded(t *testing.T) {
	run := newBlockingRunner()
	m, _ := newManagerWithPolicy(t, run, env.Policy{ExecTimeout: 50 * time.Millisecond})
	e, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}

	for _, asked := range []time.Duration{0, time.Hour} {
		start := time.Now()
		_, err := m.Exec(context.Background(), e.ID, runner.Command{Argv: []string{"sleep"}}, asked)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("timeout %v: err = %v, want the deadline", asked, err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("timeout %v: the command ran for %v", asked, elapsed)
		}
		<-run.started
	}
}

func TestCaptureWaitsForARunningExec(t *testing.T) {
	run := newBlockingRunner()
	m, _ := newManagerWith(t, run)
	e, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}

	go m.Exec(context.Background(), e.ID, runner.Command{Argv: []string{"sleep"}}, 0)
	<-run.started

	captured := make(chan error, 1)
	go func() {
		_, err := m.Capture(e.ID)
		captured <- err
	}()
	select {
	case err := <-captured:
		t.Fatalf("capture read the layer under a running exec: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(run.release)
	if err := <-captured; err != nil {
		t.Fatal(err)
	}
}

// diffFS captures a diff rather than a whole tree, which is what makes one
// snapshot read another as a lower layer. The copy backend does not.
type diffFS struct{ layerfs.Copy }

func (f diffFS) Capture(l layerfs.Layers, dst string) (bool, error) {
	_, err := f.Copy.Capture(l, dst)
	return false, err
}

func TestDeleteSnapshotKeepsASnapshotAnotherSnapshotReads(t *testing.T) {
	m, _ := newManagerWithFS(t, diffFS{}, &recordingRunner{}, env.DefaultPolicy())
	e, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	base, err := m.Capture(e.ID)
	if err != nil {
		t.Fatal(err)
	}
	fork, err := m.Clone(base.ID, runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	stacked, err := m.Capture(fork.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Destroy(fork.ID); err != nil {
		t.Fatal(err)
	}

	if err := m.DeleteSnapshot(base.ID); !errors.Is(err, env.ErrInUse) {
		t.Fatalf("deleting a lower layer of snapshot %s: %v", stacked.ID, err)
	}
	if _, err := m.Clone(stacked.ID, runner.Limits{}); err != nil {
		t.Fatalf("clone of the stacked snapshot: %v", err)
	}
}
