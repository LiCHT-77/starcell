package runner

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
)

// Exec runs the command as a plain child process with its working directory
// inside the environment root. It provides no isolation and exists so the
// runtime is usable on a developer machine without Linux.
type Exec struct{}

func (Exec) Name() string { return "exec" }

func (Exec) Isolated() bool { return false }

func (Exec) Run(ctx context.Context, spec Spec, cmd Command) (Result, error) {
	if len(cmd.Argv) == 0 {
		return Result{}, fmt.Errorf("runner: empty argv")
	}
	dir, err := guestPath(spec.Root, cmd.Cwd)
	if err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Result{}, err
	}
	c := exec.CommandContext(ctx, cmd.Argv[0], cmd.Argv[1:]...)
	c.Dir = dir
	c.Env = envSlice(cmd.Env)
	c.Stdin = bytes.NewReader(cmd.Stdin)
	var stdout, stderr bytes.Buffer
	c.Stdout = &stdout
	c.Stderr = &stderr
	code, err := exitCode(c.Run())
	if err != nil {
		return Result{}, err
	}
	return Result{ExitCode: code, Stdout: stdout.String(), Stderr: stderr.String()}, nil
}
