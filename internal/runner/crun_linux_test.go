//go:build linux

package runner_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LiCHT-77/starcell/internal/network"
	"github.com/LiCHT-77/starcell/internal/runner"
)

// A busybox rootfs is enough to run a shell, and the environment runs its own,
// not the host's.
func rootfs(t *testing.T) string {
	t.Helper()
	busybox, err := os.ReadFile("/bin/busybox")
	if err != nil {
		t.Skip("no busybox to build a rootfs from:", err)
	}
	root := t.TempDir()
	for _, dir := range []string{"bin", "proc", "dev", "sys", "tmp", "root"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "bin", "busybox"), busybox, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, applet := range []string{"sh", "sleep", "yes", "head", "echo", "unshare", "cat", "rm", "mknod"} {
		if err := os.Symlink("busybox", filepath.Join(root, "bin", applet)); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func crun(t *testing.T) *runner.Crun {
	t.Helper()
	return crunOn(t, filepath.Join(t.TempDir(), "run"), network.Host{})
}

func crunOn(t *testing.T, stateDir string, nw network.Network) *runner.Crun {
	t.Helper()
	run, err := runner.Open("crun", stateDir, nw)
	if err != nil {
		t.Skip(err)
	}
	return run.(*runner.Crun)
}

// A daemon that is killed leaves its containers running, and nothing else knows
// their ids: the next one has to clear the state dir before it starts handing
// out the same environments again.
func TestARestartReclaimsWhatTheLastDaemonLeft(t *testing.T) {
	state := filepath.Join(t.TempDir(), "run")
	run := crunOn(t, state, network.Host{})
	left := make(chan error, 1)
	go func() {
		_, err := run.Run(context.Background(), runner.Spec{
			ID: "env-restart", Root: rootfs(t), Limits: runner.Limits{MaxPIDs: 64},
		}, runner.Command{Argv: []string{"/bin/sleep", "600"}})
		left <- err
	}()
	for start := time.Now(); ; {
		out, err := exec.Command(run.Binary, "--root", state, "list").Output()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(out), "running") {
			break
		}
		if time.Since(start) > 10*time.Second {
			t.Fatalf("the container never started: %s", out)
		}
		time.Sleep(20 * time.Millisecond)
	}

	crunOn(t, state, network.Host{})

	select {
	case <-left:
	case <-time.After(10 * time.Second):
		t.Fatal("the leftover command survived the restart")
	}
	if out, err := exec.Command(run.Binary, "--root", state, "list", "-q").Output(); err != nil {
		t.Fatal(err)
	} else if strings.TrimSpace(string(out)) != "" {
		t.Errorf("crun state left behind: %q", out)
	}
}

func TestCancellationStopsTheCommand(t *testing.T) {
	run := crun(t)
	spec := runner.Spec{ID: "env-cancel", Root: rootfs(t), Limits: runner.Limits{MaxPIDs: 64}}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := run.Run(ctx, spec, runner.Command{Argv: []string{"/bin/sleep", "30"}})
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the deadline", err)
	}
	if elapsed > 10*time.Second {
		t.Errorf("the command kept running for %v after the deadline", elapsed)
	}
	if out, err := exec.Command(run.Binary, "--root", run.StateDir, "list", "-q").Output(); err != nil {
		t.Fatal(err)
	} else if strings.TrimSpace(string(out)) != "" {
		t.Errorf("crun state left behind: %q", out)
	}
}

func TestOutputIsCapped(t *testing.T) {
	run := crun(t)
	spec := runner.Spec{ID: "env-output", Root: rootfs(t), Limits: runner.Limits{MaxPIDs: 64}}
	res, err := run.Run(context.Background(), spec, runner.Command{
		Argv: []string{"/bin/sh", "-c", "yes 0123456789abcdef | head -c 4000000"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated {
		t.Error("4 MB of output was not reported as truncated")
	}
	if len(res.Stdout) > 1<<20 {
		t.Errorf("stdout kept %d bytes", len(res.Stdout))
	}
}

// A device node would be the shortest way out of an environment that runs as
// the host's root, and overlay still has to let a lower-layer file be removed.
func TestDeviceNodesAreDeniedAndRemovalStillWorks(t *testing.T) {
	run := crun(t)
	root := rootfs(t)
	if err := os.WriteFile(filepath.Join(root, "victim"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := runner.Spec{ID: "env-mknod", Root: root, Limits: runner.Limits{MaxPIDs: 64}}
	res, err := run.Run(context.Background(), spec, runner.Command{
		Argv: []string{"/bin/sh", "-c", "rm /victim && echo removed; mknod /disk b 8 0 || echo denied"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Stdout != "removed\ndenied\n" {
		t.Fatalf("stdout = %q (stderr %q), want the removal to work and mknod to fail", res.Stdout, res.Stderr)
	}
}

// The absolute CPU cap has to reach the cgroup, which the environment sees
// through its own cgroup namespace. The quota is written the same way under
// cgroups v1 and v2, under different names.
func TestCPUPercentReachesTheCgroup(t *testing.T) {
	run := crun(t)
	spec := runner.Spec{ID: "env-cpu", Root: rootfs(t), Limits: runner.Limits{MaxPIDs: 64, CPUPercent: 50}}
	res, err := run.Run(context.Background(), spec, runner.Command{
		Argv: []string{"/bin/sh", "-c", cgroupQuota},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.Stdout, "50000") {
		t.Fatalf("cpu quota = %q (stderr %q), want half a core", res.Stdout, res.Stderr)
	}
}

const cgroupQuota = "cat /sys/fs/cgroup/cpu.max 2>/dev/null || cat /sys/fs/cgroup/cpu/cpu.cfs_quota_us"

// The seccomp filter denies a nested user namespace, which would otherwise hand
// back the capabilities the container does not have.
func TestNestedUserNamespaceIsDenied(t *testing.T) {
	run := crun(t)
	spec := runner.Spec{ID: "env-userns", Root: rootfs(t), Limits: runner.Limits{MaxPIDs: 64}}
	res, err := run.Run(context.Background(), spec, runner.Command{
		Argv: []string{"/bin/sh", "-c", "echo $(echo forked); unshare -U /bin/echo escaped"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.Stdout, "forked\n") {
		t.Fatalf("an ordinary fork stopped working: %+v", res)
	}
	if strings.Contains(res.Stdout, "escaped") {
		t.Errorf("a nested user namespace was allowed: %+v", res)
	}
}

// Two commands in one environment run in their own cgroups, so stopping one
// does not take the other's processes with it.
func TestParallelCommandsInOneEnvironmentDoNotKillEachOther(t *testing.T) {
	run := crun(t)
	spec := runner.Spec{ID: "env-parallel", Root: rootfs(t), Limits: runner.Limits{MaxPIDs: 64}}
	survivor := make(chan runner.Result, 1)
	go func() {
		res, err := run.Run(context.Background(), spec, runner.Command{
			Argv: []string{"/bin/sh", "-c", "sleep 3; echo survived"},
		})
		if err != nil {
			t.Error(err)
		}
		survivor <- res
	}()
	time.Sleep(500 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := run.Run(ctx, spec, runner.Command{Argv: []string{"/bin/sleep", "30"}}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the deadline", err)
	}

	res := <-survivor
	if res.Stdout != "survived\n" {
		t.Fatalf("stdout = %q (exit %d, stderr %q), want the other command to have finished",
			res.Stdout, res.ExitCode, res.Stderr)
	}
}
