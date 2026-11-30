package env_test

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/LiCHT-77/starcell/internal/env"
	"github.com/LiCHT-77/starcell/internal/runner"
)

// The count of commands says nothing about the memory they are allowed between
// them: 128 commands at the default 2 GiB promise 256 GiB, and the allocation
// that cannot hold it takes the daemon with it.
func TestACommandWaitsForTheMemoryItPromises(t *testing.T) {
	run := newBlockingRunner()
	policy := env.DefaultPolicy()
	policy.MemoryBudget = 2 << 30
	policy.Limits.MemoryBytes = 1 << 30
	m, _ := newManagerWithPolicy(t, run, policy)

	ids := []string{}
	for range 3 {
		e, err := m.Create("base", runner.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, e.ID)
	}
	for _, id := range ids {
		go m.Exec(context.Background(), id, runner.Command{Argv: []string{"sleep"}}, 0)
	}

	for range 2 {
		select {
		case <-run.started:
		case <-time.After(5 * time.Second):
			t.Fatal("the commands that fit the budget did not start")
		}
	}
	select {
	case <-run.started:
		t.Fatal("a third command started with the budget already promised away")
	case <-time.After(300 * time.Millisecond):
	}

	close(run.release)
	select {
	case <-run.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting command never got the memory the others gave back")
	}
}

// A command that can never fit is told so instead of waiting for room that is
// not coming.
func TestACommandBiggerThanTheBudgetIsRefused(t *testing.T) {
	policy := env.DefaultPolicy()
	policy.MemoryBudget = 1 << 30
	m, _ := newManagerWithPolicy(t, &recordingRunner{}, policy)
	e, err := m.Create("base", runner.Limits{MemoryBytes: 2 << 30})
	if err != nil {
		t.Fatal(err)
	}

	_, err = m.Exec(context.Background(), e.ID, runner.Command{Argv: []string{"true"}}, 0)
	if !errors.Is(err, env.ErrInvalid) {
		t.Fatalf("err = %v, want it refused", err)
	}
}

// What the daemon reads when nobody tells it: its own cgroup under an
// orchestrator, the machine's memory otherwise.
func TestTheBudgetIsReadFromWhereTheDaemonRuns(t *testing.T) {
	budget := env.MemoryBudget()
	if runtime.GOOS != "linux" {
		if budget != 0 {
			t.Fatalf("budget = %d on %s, where nothing says", budget, runtime.GOOS)
		}
		return
	}
	if budget <= 0 {
		t.Fatalf("budget = %d on linux, want the cgroup's limit or the machine's memory", budget)
	}
	t.Logf("budget = %d MiB", budget>>20)
}
