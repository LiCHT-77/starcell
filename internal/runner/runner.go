package runner

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
)

// Limits is the per-environment resource budget enforced by the runner.
type Limits struct {
	MemoryBytes int64 `json:"memoryBytes,omitempty"`
	CPUWeight   int   `json:"cpuWeight,omitempty"`
	MaxPIDs     int   `json:"maxPids,omitempty"`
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
	ExitCode int    `json:"exitCode"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

type Runner interface {
	Name() string
	Run(ctx context.Context, spec Spec, cmd Command) (Result, error)
	Isolated() bool
}

var ErrUnsupported = errors.New("runner: backend unsupported on this platform")

func Open(name string) (Runner, error) {
	switch name {
	case "", "auto":
		return defaultRunner()
	case "crun":
		return openCrun()
	}
	return nil, fmt.Errorf("runner: unknown backend %q", name)
}

func exitCode(err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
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
