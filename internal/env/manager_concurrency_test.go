package env_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/LiCHT-77/starcell/internal/env"
	"github.com/LiCHT-77/starcell/internal/runner"
)

// blockingRunner holds the process inside Run until the test releases it, so a
// request can be made to arrive while another one is still running.
type blockingRunner struct {
	started chan string
	release chan struct{}
}

func newBlockingRunner() *blockingRunner {
	return &blockingRunner{started: make(chan string, 1), release: make(chan struct{})}
}

func (*blockingRunner) Name() string { return "blocking" }

func (*blockingRunner) Isolation() runner.Isolation { return runner.Isolation{} }

func (r *blockingRunner) Run(_ context.Context, spec runner.Spec, _ runner.Command) (runner.Result, error) {
	r.started <- spec.Root
	<-r.release
	if _, err := os.Stat(spec.Root); err != nil {
		return runner.Result{}, err
	}
	return runner.Result{}, nil
}

func TestDestroyWaitsForARunningExec(t *testing.T) {
	run := newBlockingRunner()
	m, root := newManagerWith(t, run)
	e, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}

	execErr := make(chan error, 1)
	go func() {
		_, err := m.Exec(context.Background(), e.ID, runner.Command{Argv: []string{"sleep"}})
		execErr <- err
	}()
	<-run.started

	destroyed := make(chan error, 1)
	go func() { destroyed <- m.Destroy(e.ID) }()
	select {
	case err := <-destroyed:
		t.Fatalf("destroy finished under a running exec: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	close(run.release)
	if err := <-execErr; err != nil {
		t.Fatalf("exec lost its root: %v", err)
	}
	if err := <-destroyed; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "environments", e.ID)); !os.IsNotExist(err) {
		t.Fatalf("environment directory left behind after destroy: %v", err)
	}
}

func TestCaptureWaitsForARunningExec(t *testing.T) {
	run := newBlockingRunner()
	m, _ := newManagerWith(t, run)
	e, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}

	go m.Exec(context.Background(), e.ID, runner.Command{Argv: []string{"sleep"}})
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

func TestDeleteSnapshotKeepsASnapshotAnotherSnapshotReads(t *testing.T) {
	m, _, _ := newManager(t)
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
