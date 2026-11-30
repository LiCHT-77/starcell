// Package network decides what a command in an environment can reach. The
// daemon's own namespace is the weakest of the choices: the environment shares
// the host's loopback and its port space with every other environment.
package network

import (
	"errors"
	"fmt"
)

type Network interface {
	Name() string
	// Attach prepares the network one command runs in. path is the network
	// namespace to join, empty for a backend that leaves the command where the
	// daemon is.
	Attach(id string) (path string, release func(), err error)
	// ResolvConf is a file to bind over the environment's /etc/resolv.conf, or
	// empty to leave the image's own in place.
	ResolvConf() string
}

var ErrUnsupported = errors.New("network: backend unsupported on this platform")

// Open starts a backend on stateDir, which holds what the commands it attaches
// need on disk.
func Open(name, stateDir string) (Network, error) {
	switch name {
	case "", "auto", "nat":
		return openNAT(stateDir)
	case "host":
		return Host{}, nil
	}
	return nil, fmt.Errorf("network: unknown backend %q", name)
}

// Host leaves the command in the daemon's network namespace.
type Host struct{}

func (Host) Name() string { return "host" }

func (Host) Attach(string) (string, func(), error) { return "", func() {}, nil }

func (Host) ResolvConf() string { return "" }
