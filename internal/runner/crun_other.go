//go:build !linux

package runner

func defaultRunner() (Runner, error) { return nil, ErrUnsupported }

func openCrun() (Runner, error) { return nil, ErrUnsupported }
