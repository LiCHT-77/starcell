//go:build linux

package runner

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const cgroupRoot = "/sys/fs/cgroup"

// cgroupParent is the cgroup the commands are created under, as a path from the
// root of the hierarchy. On cgroup v2 a cgroup holding processes cannot hand
// controllers to its children, so the daemon moves itself into a leaf of its
// own cgroup and delegates from there. Without this the commands land in a
// cgroup without memory.max and the runner cannot hold them to their limits.
func cgroupParent() (string, error) {
	controllers, err := os.ReadFile(filepath.Join(cgroupRoot, "cgroup.controllers"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", fmt.Errorf("runner: read cgroup controllers: %w", err)
	}
	self, err := selfCgroup()
	if err != nil {
		return "", err
	}
	base := filepath.Join(cgroupRoot, self)
	if err := os.MkdirAll(filepath.Join(base, "daemon"), 0o755); err != nil {
		return "", fmt.Errorf("runner: cgroup for the daemon: %w", err)
	}
	if err := moveProcs(base, filepath.Join(base, "daemon")); err != nil {
		return "", err
	}
	var wanted []string
	for _, c := range strings.Fields(string(controllers)) {
		if c == "cpu" || c == "memory" || c == "pids" {
			wanted = append(wanted, "+"+c)
		}
	}
	subtree := filepath.Join(base, "cgroup.subtree_control")
	if err := os.WriteFile(subtree, []byte(strings.Join(wanted, " ")), 0o644); err != nil {
		return "", fmt.Errorf("runner: delegate %v in %s: %w", wanted, subtree, err)
	}
	return self, nil
}

func selfCgroup() (string, error) {
	out, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return "", fmt.Errorf("runner: read own cgroup: %w", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if path, ok := strings.CutPrefix(line, "0::"); ok {
			return path, nil
		}
	}
	return "", fmt.Errorf("runner: no cgroup v2 entry in /proc/self/cgroup")
}

func moveProcs(from, to string) error {
	// A write takes one pid, and moving one can let a process fork another into
	// the cgroup being emptied, so read the list again until it stays empty.
	for attempt := 0; attempt < 10; attempt++ {
		pids, err := os.ReadFile(filepath.Join(from, "cgroup.procs"))
		if err != nil {
			return fmt.Errorf("runner: read %s: %w", from, err)
		}
		if len(strings.Fields(string(pids))) == 0 {
			return nil
		}
		for _, pid := range strings.Fields(string(pids)) {
			if err := os.WriteFile(filepath.Join(to, "cgroup.procs"), []byte(pid), 0o644); err != nil &&
				!errors.Is(err, fs.ErrNotExist) && !errors.Is(err, os.ErrPermission) {
				return fmt.Errorf("runner: move %s to %s: %w", pid, to, err)
			}
		}
	}
	return fmt.Errorf("runner: %s still holds processes", from)
}
