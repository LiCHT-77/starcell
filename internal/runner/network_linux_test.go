//go:build linux

package runner_test

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LiCHT-77/starcell/internal/network"
	"github.com/LiCHT-77/starcell/internal/runner"
)

// The nat backend writes to the host's bridge, iptables and sysctls, so these
// tests only run in the disposable rig scripts/test-linux.sh builds, which is
// what STARCELL_TEST_ROOT marks.
func crunNAT(t *testing.T) *runner.Crun {
	t.Helper()
	if os.Getenv("STARCELL_TEST_ROOT") == "" {
		t.Skip("STARCELL_TEST_ROOT is unset: the nat backend would rewrite this host's network")
	}
	nw, err := network.Open("nat", filepath.Join(t.TempDir(), "run"))
	if err != nil {
		t.Skip(err)
	}
	return crunOn(t, filepath.Join(t.TempDir(), "run"), nw)
}

// netRootfs adds the applets these tests need to reach the network.
func netRootfs(t *testing.T) string {
	t.Helper()
	root := rootfs(t)
	for _, applet := range []string{"nc", "ip", "nslookup"} {
		if err := os.Symlink("busybox", filepath.Join(root, "bin", applet)); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func listenOnEverything(t *testing.T, answer string) int {
	t.Helper()
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			fmt.Fprint(conn, answer)
			conn.Close()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func hostAddress(t *testing.T) string {
	t.Helper()
	conn, err := net.Dial("udp", "10.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP.String()
}

// A command that reaches the host's own services reaches whatever else runs on
// the host: the agent runtime, the orchestrator's API, another environment's
// ports.
func TestTheEnvironmentCannotReachTheHostsServices(t *testing.T) {
	run := crunNAT(t)
	port := listenOnEverything(t, "HOST SERVICE\n")
	if conn, err := net.Dial("tcp", net.JoinHostPort(hostAddress(t), fmt.Sprint(port))); err != nil {
		t.Fatalf("the listener the test depends on is unreachable from the host itself: %v", err)
	} else {
		conn.Close()
	}

	res, err := run.Run(context.Background(), runner.Spec{
		ID: "env-host", Root: netRootfs(t), Limits: runner.Limits{MaxPIDs: 64},
	}, runner.Command{Argv: []string{"/bin/sh", "-c", fmt.Sprintf(
		"nc -w 2 127.0.0.1 %d; nc -w 2 %s %d; echo done", port, hostAddress(t), port)}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Stdout, "HOST SERVICE") {
		t.Fatalf("the environment reached a service on the host: %q", res.Stdout)
	}
	if !strings.Contains(res.Stdout, "done") {
		t.Fatalf("the command did not run: %+v", res)
	}
}

// Two agents are two environments. Neither is supposed to find the other.
func TestOneEnvironmentCannotReachAnother(t *testing.T) {
	run := crunNAT(t)
	root := netRootfs(t)
	listening := make(chan struct{})
	go func() {
		close(listening)
		run.Run(context.Background(), runner.Spec{ID: "env-peer-a", Root: root, Limits: runner.Limits{MaxPIDs: 64}},
			runner.Command{Argv: []string{"/bin/sh", "-c", "nc -ll -p 9000 -e /bin/echo PEER"}})
	}()
	<-listening
	// The first attachment of a fresh backend takes the first address.
	peer := "10.88.0.2"
	deadline := time.Now().Add(10 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", peer+":9000", time.Second)
		if err == nil {
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the peer environment never listened on %s: %v", peer, err)
		}
		time.Sleep(50 * time.Millisecond)
	}

	res, err := run.Run(context.Background(), runner.Spec{ID: "env-peer-b", Root: root, Limits: runner.Limits{MaxPIDs: 64}},
		runner.Command{Argv: []string{"/bin/sh", "-c", "nc -w 2 " + peer + " 9000; echo done"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Stdout, "PEER") {
		t.Fatalf("one environment reached another: %q", res.Stdout)
	}
	if !strings.Contains(res.Stdout, "done") {
		t.Fatalf("the command did not run: %+v", res)
	}
}

// Isolation that takes the internet with it is not usable: the environment is
// where apt-get and npm run.
func TestTheEnvironmentStillReachesTheOutside(t *testing.T) {
	run := crunNAT(t)
	const outside = "1.1.1.1:443"
	if conn, err := net.DialTimeout("tcp", outside, 3*time.Second); err != nil {
		t.Skip("the host itself cannot reach", outside, err)
	} else {
		conn.Close()
	}
	res, err := run.Run(context.Background(), runner.Spec{
		ID: "env-egress", Root: netRootfs(t), Limits: runner.Limits{MaxPIDs: 64},
	}, runner.Command{Argv: []string{"/bin/sh", "-c",
		"nc -w 3 1.1.1.1 443 </dev/null && echo reached; cat /etc/resolv.conf; nslookup example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Stdout, "reached") {
		t.Fatalf("the environment lost its egress: %+v", res)
	}
	if !strings.Contains(res.Stdout, "nameserver") {
		t.Fatalf("the environment got no resolver: %+v", res)
	}
	if !strings.Contains(res.Stdout, "Address") {
		t.Fatalf("name resolution did not answer: %q (stderr %q)", res.Stdout, res.Stderr)
	}
}

// What the namespace costs is what decides whether it can be the default.
func TestWhatTheNamespaceCostsPerCommand(t *testing.T) {
	root := netRootfs(t)
	cmd := runner.Command{Argv: []string{"/bin/echo", "x"}}
	for _, backend := range []struct {
		name string
		run  func(*testing.T) *runner.Crun
	}{{"host", crun}, {"nat", crunNAT}} {
		run := backend.run(t)
		spec := runner.Spec{ID: "env-cost-" + backend.name, Root: root, Limits: runner.Limits{MaxPIDs: 64}}
		if _, err := run.Run(context.Background(), spec, cmd); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		const runs = 10
		for range runs {
			if _, err := run.Run(context.Background(), spec, cmd); err != nil {
				t.Fatal(err)
			}
		}
		t.Logf("%s: %v per command", backend.name, time.Since(start)/runs)
	}
}
