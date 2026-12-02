//go:build linux

package runner

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/LiCHT-77/starcell/internal/network"
)

const (
	maxStreamBytes = 1 << 20
	killGrace      = 5 * time.Second
)

func defaultRunner(stateDir string, net network.Network) (Runner, error) {
	return openCrun(stateDir, net)
}

func openCrun(stateDir string, net network.Network) (Runner, error) {
	bin, err := exec.LookPath("crun")
	if err != nil {
		return nil, fmt.Errorf("runner: crun not found in PATH: %w", err)
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, err
	}
	parent, err := cgroupParent()
	if err != nil {
		return nil, err
	}
	c := &Crun{Binary: bin, StateDir: stateDir, Network: net, CgroupParent: parent}
	return c, c.reclaim()
}

type Crun struct {
	Binary       string
	StateDir     string
	Network      network.Network
	CgroupParent string
}

func (*Crun) Name() string { return "crun" }

func (c *Crun) Isolation() Isolation {
	namespaces := []string{"pid", "ipc", "uts", "mount", "cgroup"}
	if c.Network.Name() != "host" {
		namespaces = append(namespaces, "network")
	}
	return Isolation{
		Namespaces:    namespaces,
		Network:       c.Network.Name(),
		Seccomp:       "denylist",
		UserNamespace: false,
	}
}

func (c *Crun) Run(ctx context.Context, spec Spec, cmd Command) (Result, error) {
	if len(cmd.Argv) == 0 {
		return Result{}, fmt.Errorf("runner: empty argv")
	}
	bundle, err := os.MkdirTemp(c.StateDir, "bundle-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(bundle)
	id := spec.ID + "-" + randomHex(4)
	netns, detach, err := c.Network.Attach(id)
	if err != nil {
		return Result{}, err
	}
	defer detach()
	config, err := json.Marshal(c.ociConfig(spec, cmd, id, netns))
	if err != nil {
		return Result{}, err
	}
	if err := os.WriteFile(filepath.Join(bundle, "config.json"), config, 0o600); err != nil {
		return Result{}, err
	}
	defer c.remove(id)

	proc := exec.CommandContext(ctx, c.Binary, "--root", c.StateDir, "run", "--bundle", bundle, id)
	proc.Cancel = func() error { return c.crun("kill", "--all", id, "KILL") }
	proc.WaitDelay = killGrace
	stdout, stderr := &capped{limit: maxStreamBytes}, &capped{limit: maxStreamBytes}
	proc.Stdin = bytes.NewReader(cmd.Stdin)
	proc.Stdout = stdout
	proc.Stderr = stderr
	runErr := proc.Run()
	if ctx.Err() != nil {
		return Result{}, fmt.Errorf("runner: %s stopped: %w", id, ctx.Err())
	}
	code, err := exitCode(runErr)
	if err != nil {
		return Result{}, fmt.Errorf("runner: crun run: %w: %s", err, stderr)
	}
	return Result{
		ExitCode:  code,
		Stdout:    stdout.String(),
		Stderr:    stderr.String(),
		Truncated: stdout.truncated() || stderr.truncated(),
	}, nil
}

// reclaim clears what an earlier daemon left in the state dir. Those containers
// write to the same environments as the ones this daemon is about to start, and
// nothing else is going to stop them: the daemon that knew their ids is gone.
func (c *Crun) reclaim() error {
	left, err := c.containers()
	if err != nil {
		return err
	}
	for _, id := range left {
		c.remove(id)
	}
	bundles, err := filepath.Glob(filepath.Join(c.StateDir, "bundle-*"))
	if err != nil {
		return err
	}
	for _, bundle := range bundles {
		if err := os.RemoveAll(bundle); err != nil {
			return err
		}
	}
	// The end state is what decides, not whether each delete worked: one that
	// went away on its own in between is reclaimed, and one that will not die is
	// a reason to refuse to start, since it keeps writing to an environment this
	// daemon is about to hand out.
	if left, err = c.containers(); err != nil {
		return err
	} else if len(left) > 0 {
		return fmt.Errorf("runner: %v left running in %s", left, c.StateDir)
	}
	return nil
}

func (c *Crun) containers() ([]string, error) {
	out, err := exec.Command(c.Binary, "--root", c.StateDir, "list", "-q").Output()
	if err != nil {
		return nil, fmt.Errorf("runner: crun list: %w", err)
	}
	return strings.Fields(string(out)), nil
}

// crun run leaves a stopped container in its state dir when it is killed.
func (c *Crun) remove(id string) {
	c.crun("delete", "--force", id)
}

func (c *Crun) crun(args ...string) error {
	out, err := exec.Command(c.Binary, append([]string{"--root", c.StateDir}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("runner: crun %s: %w: %s", args[0], err, out)
	}
	return nil
}

func (c *Crun) ociConfig(spec Spec, cmd Command, id, netns string) map[string]any {
	namespaces := []map[string]any{
		{"type": "pid"}, {"type": "ipc"}, {"type": "uts"}, {"type": "mount"}, {"type": "cgroup"},
	}
	if netns != "" {
		namespaces = append(namespaces, map[string]any{"type": "network", "path": netns})
	}
	linux := map[string]any{
		"namespaces": namespaces,
		// Under the environment, so the commands of one environment are grouped,
		// but one per command: crun signals and deletes a whole cgroup, which on a
		// shared one reaches the other commands of the same environment.
		"cgroupsPath": filepath.Join(c.CgroupParent, "starcell", spec.ID, id),
		"resources":   resources(spec.Limits),
		"seccomp":     seccomp(),
		"maskedPaths": []string{
			"/proc/acpi", "/proc/kcore", "/proc/keys", "/proc/latency_stats",
			"/proc/timer_list", "/proc/sched_debug", "/sys/firmware",
		},
		"readonlyPaths": []string{
			"/proc/asound", "/proc/bus", "/proc/fs", "/proc/irq", "/proc/sys", "/proc/sysrq-trigger",
		},
	}
	cwd := cmd.Cwd
	if cwd == "" {
		cwd = "/"
	}
	mounts := []map[string]any{
		{"destination": "/proc", "type": "proc", "source": "proc"},
		{"destination": "/dev", "type": "tmpfs", "source": "tmpfs",
			"options": []string{"nosuid", "strictatime", "mode=755", "size=65536k"}},
		{"destination": "/dev/pts", "type": "devpts", "source": "devpts",
			"options": []string{"nosuid", "noexec", "newinstance", "ptmxmode=0666", "mode=0620"}},
		{"destination": "/dev/shm", "type": "tmpfs", "source": "shm",
			"options": []string{"nosuid", "noexec", "nodev", "mode=1777", "size=65536k"}},
		{"destination": "/sys", "type": "sysfs", "source": "sysfs",
			"options": []string{"nosuid", "noexec", "nodev", "ro"}},
		// Read-only, so a build tool can size itself to the limits it runs under
		// without being able to change them.
		{"destination": "/sys/fs/cgroup", "type": "cgroup", "source": "cgroup",
			"options": []string{"nosuid", "noexec", "nodev", "relatime", "ro"}},
		{"destination": "/tmp", "type": "tmpfs", "source": "tmpfs",
			"options": []string{"nosuid", "nodev", "mode=1777"}},
	}
	// Bound rather than written into the environment, so the resolver of the
	// network it happens to be attached to does not end up in its snapshots.
	if resolv := c.Network.ResolvConf(); resolv != "" {
		mounts = append(mounts, map[string]any{
			"destination": "/etc/resolv.conf", "type": "bind", "source": resolv,
			"options": []string{"bind", "ro"},
		})
	}
	return map[string]any{
		"ociVersion": "1.0.2",
		"hostname":   spec.ID,
		"root":       map[string]any{"path": spec.Root, "readonly": false},
		"process": map[string]any{
			"terminal":        false,
			"user":            map[string]any{"uid": 0, "gid": 0},
			"args":            cmd.Argv,
			"env":             envSlice(cmd.Env),
			"cwd":             cwd,
			"noNewPrivileges": true,
			"capabilities":    capabilities(),
		},
		"mounts": mounts,
		"linux":  linux,
	}
}

const cpuPeriod = 100000

func resources(l Limits) map[string]any {
	out := map[string]any{}
	if l.MemoryBytes > 0 {
		out["memory"] = map[string]any{"limit": l.MemoryBytes}
	}
	if cpu := map[string]any{}; l.CPUShares > 0 || l.CPUPercent > 0 {
		if l.CPUShares > 0 {
			cpu["shares"] = l.CPUShares
		}
		if l.CPUPercent > 0 {
			cpu["period"] = cpuPeriod
			cpu["quota"] = l.CPUPercent * cpuPeriod / 100
		}
		out["cpu"] = cpu
	}
	if l.MaxPIDs > 0 {
		out["pids"] = map[string]any{"limit": l.MaxPIDs}
	}
	return out
}

// Without a user namespace the environment runs as the host's root, so a device
// node it could create would read the host's disks. The kernel writes overlay
// whiteouts with the mounter's credentials, not the task's, so removing a file
// that only exists in a lower layer does not need CAP_MKNOD either.
func capabilities() map[string]any {
	set := []string{
		"CAP_CHOWN", "CAP_DAC_OVERRIDE", "CAP_FOWNER", "CAP_FSETID", "CAP_KILL",
		"CAP_SETGID", "CAP_SETUID", "CAP_SETPCAP", "CAP_NET_BIND_SERVICE", "CAP_SYS_CHROOT",
	}
	return map[string]any{"bounding": set, "effective": set, "permitted": set}
}

// seccomp denies what the capability set does not already gate: a nested user
// namespace would hand the environment back the capabilities taken from it, and
// the rest is kernel attack surface no development workload needs.
func seccomp() map[string]any {
	const cloneNewUser = 0x10000000
	denied := []string{
		"add_key", "request_key", "keyctl", "bpf", "perf_event_open", "userfaultfd",
		"kexec_load", "kexec_file_load", "init_module", "finit_module", "delete_module",
		"open_by_handle_at", "fsopen", "fsconfig", "fsmount", "open_tree", "move_mount",
		"io_uring_setup", "io_uring_enter", "io_uring_register",
	}
	return map[string]any{
		"defaultAction": "SCMP_ACT_ALLOW",
		"syscalls": []map[string]any{
			{"names": denied, "action": "SCMP_ACT_ERRNO", "errnoRet": uint(syscall.EPERM)},
			// glibc falls back to clone when clone3 reports ENOSYS, and clone
			// takes its flags where seccomp can read them.
			{"names": []string{"clone3"}, "action": "SCMP_ACT_ERRNO", "errnoRet": uint(syscall.ENOSYS)},
			{"names": []string{"clone", "unshare"}, "action": "SCMP_ACT_ERRNO",
				"errnoRet": uint(syscall.EPERM),
				"args": []map[string]any{
					{"index": 0, "value": cloneNewUser, "valueTwo": cloneNewUser, "op": "SCMP_CMP_MASKED_EQ"},
				}},
		},
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}
