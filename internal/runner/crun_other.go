//go:build !linux

package runner

func defaultRunner(string) (Runner, error) { return nil, ErrUnsupported }

func openCrun(string) (Runner, error) { return nil, ErrUnsupported }
