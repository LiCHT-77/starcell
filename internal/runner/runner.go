package runner

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/LiCHT-77/starcell/internal/network"
)

// Limits is the resource budget the runner enforces on one command.
// CPUPercent is an absolute cap in percent of one core, where CPUShares only
// weighs a command against the others competing for the CPU.
type Limits struct {
	MemoryBytes int64 `json:"memoryBytes,omitempty"`
	CPUShares   int   `json:"cpuShares,omitempty"`
	CPUPercent  int   `json:"cpuPercent,omitempty"`
	MaxPIDs     int   `json:"maxPids,omitempty"`
}

// OrDefault fills the limits a request left out, so an environment created
// without any is still capped. A value the runner cannot enforce, which is any
// value that is not positive, counts as left out.
func (l Limits) OrDefault(d Limits) Limits {
	if l.MemoryBytes <= 0 {
		l.MemoryBytes = d.MemoryBytes
	}
	if l.CPUShares <= 0 {
		l.CPUShares = d.CPUShares
	}
	if l.CPUPercent <= 0 {
		l.CPUPercent = d.CPUPercent
	}
	if l.MaxPIDs <= 0 {
		l.MaxPIDs = d.MaxPIDs
	}
	return l
}

type Spec struct {
	ID     string
	Root   string
	Limits Limits
}

type Command struct {
	Argv  []string
	Cwd   string
	Env   map[string]string
	Stdin []byte
}

type Result struct {
	ExitCode  int    `json:"exitCode"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated"`
}

// Isolation is what the runner actually enforces, as the daemon reports it.
type Isolation struct {
	Namespaces    []string `json:"namespaces"`
	Network       string   `json:"network"`
	Seccomp       string   `json:"seccomp"`
	UserNamespace bool     `json:"userNamespace"`
}

type Runner interface {
	Name() string
	Run(ctx context.Context, spec Spec, cmd Command) (Result, error)
	Isolation() Isolation
}

var ErrUnsupported = errors.New("runner: backend unsupported on this platform")

// Open starts a backend on stateDir, which holds the state of the commands it
// runs. The directory has to outlive the daemon: it is what a restart reads to
// find the containers a previous one left behind. net decides what those
// commands reach.
func Open(name, stateDir string, net network.Network) (Runner, error) {
	switch name {
	case "", "auto":
		return defaultRunner(stateDir, net)
	case "crun":
		return openCrun(stateDir, net)
	}
	return nil, fmt.Errorf("runner: unknown backend %q", name)
}

func exitCode(err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ee.ExitCode() < 0 {
			return 0, fmt.Errorf("runner: killed by %v", ee.ProcessState)
		}
		return ee.ExitCode(), nil
	}
	return 0, err
}

func envSlice(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	return out
}

// capped keeps the head of a stream so one noisy command cannot exhaust the
// daemon's memory.
type capped struct {
	limit   int
	written int
	buf     strings.Builder
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.limit - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(room, len(p))])
	}
	c.written += len(p)
	return len(p), nil
}

func (c *capped) String() string { return c.buf.String() }

func (c *capped) truncated() bool { return c.written > c.limit }
