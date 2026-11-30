package runner

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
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
	case "exec":
		return Exec{}, nil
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

// guestPath maps an absolute path inside the environment to a host path under root.
func guestPath(root, p string) (string, error) {
	if p == "" {
		p = "/"
	}
	clean := filepath.Join("/", filepath.Clean(p))
	host := filepath.Join(root, clean)
	if host != root && !strings.HasPrefix(host, root+string(filepath.Separator)) {
		return "", fmt.Errorf("runner: path %q escapes the environment", p)
	}
	return host, nil
}
