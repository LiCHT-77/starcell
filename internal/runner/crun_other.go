//go:build !linux

package runner

import "github.com/LiCHT-77/starcell/internal/network"

func defaultRunner(string, network.Network) (Runner, error) { return nil, ErrUnsupported }

func openCrun(string, network.Network) (Runner, error) { return nil, ErrUnsupported }
