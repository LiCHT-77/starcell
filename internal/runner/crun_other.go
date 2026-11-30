//go:build !linux

package runner

func defaultRunner() (Runner, error) { return Exec{}, nil }

func openCrun() (Runner, error) { return nil, ErrUnsupported }
