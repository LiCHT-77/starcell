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
)

func defaultRunner() (Runner, error) { return openCrun() }

func openCrun() (Runner, error) {
	bin, err := exec.LookPath("crun")
	if err != nil {
		return nil, fmt.Errorf("runner: crun not found in PATH: %w", err)
	}
	state, err := os.MkdirTemp("", "asterism-crun-")
	if err != nil {
		return nil, err
	}
	return &Crun{Binary: bin, StateDir: state}, nil
}

// IDMapping maps container ids [0, Size) onto host ids starting at HostID.
type IDMapping struct {
	HostID uint32 `json:"hostID"`
	Size   uint32 `json:"size"`
}

type Crun struct {
	Binary   string
	StateDir string
	UIDMap   *IDMapping
	GIDMap   *IDMapping
}

func (*Crun) Name() string { return "crun" }

func (*Crun) Isolated() bool { return true }

func (c *Crun) Run(ctx context.Context, spec Spec, cmd Command) (Result, error) {
	if len(cmd.Argv) == 0 {
		return Result{}, fmt.Errorf("runner: empty argv")
	}
	bundle, err := os.MkdirTemp(c.StateDir, "bundle-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(bundle)
	config, err := json.Marshal(c.ociConfig(spec, cmd))
	if err != nil {
		return Result{}, err
	}
	if err := os.WriteFile(filepath.Join(bundle, "config.json"), config, 0o600); err != nil {
		return Result{}, err
	}
	id := spec.ID + "-" + randomHex(4)
	proc := exec.CommandContext(ctx, c.Binary, "--root", c.StateDir, "run", "--bundle", bundle, id)
	proc.Stdin = bytes.NewReader(cmd.Stdin)
	var stdout, stderr bytes.Buffer
	proc.Stdout = &stdout
	proc.Stderr = &stderr
	code, err := exitCode(proc.Run())
	if err != nil {
		return Result{}, fmt.Errorf("runner: crun run: %w: %s", err, stderr.String())
	}
	return Result{ExitCode: code, Stdout: stdout.String(), Stderr: stderr.String()}, nil
}

func (c *Crun) ociConfig(spec Spec, cmd Command) map[string]any {
	namespaces := []map[string]any{
		{"type": "pid"}, {"type": "ipc"}, {"type": "uts"}, {"type": "mount"}, {"type": "cgroup"},
	}
	linux := map[string]any{
		"namespaces":  namespaces,
		"cgroupsPath": "asterism/" + spec.ID,
		"resources":   resources(spec.Limits),
		"maskedPaths": []string{
			"/proc/acpi", "/proc/kcore", "/proc/keys", "/proc/latency_stats",
			"/proc/timer_list", "/proc/sched_debug", "/sys/firmware",
		},
		"readonlyPaths": []string{
			"/proc/asound", "/proc/bus", "/proc/fs", "/proc/irq", "/proc/sys", "/proc/sysrq-trigger",
		},
	}
	if c.UIDMap != nil && c.GIDMap != nil {
		namespaces = append(namespaces, map[string]any{"type": "user"})
		linux["namespaces"] = namespaces
		linux["uidMappings"] = []map[string]any{{"containerID": 0, "hostID": c.UIDMap.HostID, "size": c.UIDMap.Size}}
		linux["gidMappings"] = []map[string]any{{"containerID": 0, "hostID": c.GIDMap.HostID, "size": c.GIDMap.Size}}
	}
	cwd := cmd.Cwd
	if cwd == "" {
		cwd = "/"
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
		"mounts": []map[string]any{
			{"destination": "/proc", "type": "proc", "source": "proc"},
			{"destination": "/dev", "type": "tmpfs", "source": "tmpfs",
				"options": []string{"nosuid", "strictatime", "mode=755", "size=65536k"}},
			{"destination": "/dev/pts", "type": "devpts", "source": "devpts",
				"options": []string{"nosuid", "noexec", "newinstance", "ptmxmode=0666", "mode=0620"}},
			{"destination": "/dev/shm", "type": "tmpfs", "source": "shm",
				"options": []string{"nosuid", "noexec", "nodev", "mode=1777", "size=65536k"}},
			{"destination": "/sys", "type": "sysfs", "source": "sysfs",
				"options": []string{"nosuid", "noexec", "nodev", "ro"}},
			{"destination": "/tmp", "type": "tmpfs", "source": "tmpfs",
				"options": []string{"nosuid", "nodev", "mode=1777"}},
		},
		"linux": linux,
	}
}

func resources(l Limits) map[string]any {
	out := map[string]any{}
	if l.MemoryBytes > 0 {
		out["memory"] = map[string]any{"limit": l.MemoryBytes}
	}
	if l.CPUWeight > 0 {
		out["cpu"] = map[string]any{"shares": l.CPUWeight}
	}
	if l.MaxPIDs > 0 {
		out["pids"] = map[string]any{"limit": l.MaxPIDs}
	}
	return out
}

func capabilities() map[string]any {
	set := []string{
		"CAP_CHOWN", "CAP_DAC_OVERRIDE", "CAP_FOWNER", "CAP_FSETID", "CAP_KILL",
		"CAP_SETGID", "CAP_SETUID", "CAP_SETPCAP", "CAP_NET_BIND_SERVICE", "CAP_SYS_CHROOT", "CAP_MKNOD",
	}
	return map[string]any{"bounding": set, "effective": set, "permitted": set}
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}
