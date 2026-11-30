//go:build !linux

package network

func openNAT(string) (Network, error) { return nil, ErrUnsupported }
