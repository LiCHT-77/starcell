//go:build linux

package network_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/LiCHT-77/starcell/internal/network"
)

// Two environments on one address would read each other's traffic, so what the
// backend hands out concurrently is the part worth pinning. It rewrites the
// host's bridge and iptables, so this only runs in the disposable rig
// scripts/test-linux.sh builds, which is what STARCELL_TEST_ROOT marks.
func TestEveryAttachmentGetsItsOwnAddress(t *testing.T) {
	if os.Getenv("STARCELL_TEST_ROOT") == "" {
		t.Skip("STARCELL_TEST_ROOT is unset: the nat backend would rewrite this host's network")
	}
	nw, err := network.Open("nat", filepath.Join(t.TempDir(), "run"))
	if err != nil {
		t.Skip(err)
	}

	const attachments = 16
	var wg sync.WaitGroup
	paths := make([]string, attachments)
	for i := range attachments {
		wg.Add(1)
		go func() {
			defer wg.Done()
			path, release, err := nw.Attach(fmt.Sprintf("env-%d", i))
			if err != nil {
				t.Error(err)
				return
			}
			t.Cleanup(release)
			paths[i] = path
		}()
	}
	wg.Wait()

	seen := map[string]string{}
	for i, path := range paths {
		if path == "" {
			t.Fatalf("attachment %d was not attached", i)
		}
		address := addressIn(t, filepath.Base(path))
		if other, ok := seen[address]; ok {
			t.Fatalf("%s and %s both got %s", other, path, address)
		}
		seen[address] = path
	}
}

func addressIn(t *testing.T, namespace string) string {
	t.Helper()
	out, err := exec.Command("ip", "-n", namespace, "-o", "-4", "addr", "show", "eth0").Output()
	if err != nil {
		t.Fatalf("reading the address of %s: %v", namespace, err)
	}
	fields := strings.Fields(string(out))
	for i, field := range fields {
		if field == "inet" && i+1 < len(fields) {
			return fields[i+1]
		}
	}
	t.Fatalf("no address in %q", out)
	return ""
}
