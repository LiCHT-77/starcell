package httpapi_test

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/LiCHT-77/starcell/internal/env"
	"github.com/LiCHT-77/starcell/internal/httpapi"
	"github.com/LiCHT-77/starcell/internal/layerfs"
	"github.com/LiCHT-77/starcell/internal/runner"
)

type idleRunner struct{}

func (idleRunner) Name() string                { return "idle" }
func (idleRunner) Isolation() runner.Isolation { return runner.Isolation{} }
func (idleRunner) Run(context.Context, runner.Spec, runner.Command) (runner.Result, error) {
	return runner.Result{}, nil
}

// A client that asks for a file and then stops reading holds the environment,
// and the mount under it, for as long as its connection lives. The deadline is
// what lets a destroy through.
func TestAStalledDownloadDoesNotHoldTheEnvironment(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "images", "base"), 0o755); err != nil {
		t.Fatal(err)
	}
	policy := env.DefaultPolicy()
	policy.TransferTimeout = 300 * time.Millisecond
	m, err := env.NewManager(root, layerfs.Copy{}, idleRunner{}, policy)
	if err != nil {
		t.Fatal(err)
	}
	e, err := m.Create("base", runner.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.WriteFile(e.ID, "/big", bytes.NewReader(make([]byte, 32<<20))); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(httpapi.Handler(m))
	defer server.Close()

	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "GET /v1/environments/%s/files?path=/big HTTP/1.1\r\nHost: x\r\n\r\n", e.ID)
	if _, err := conn.Read(make([]byte, 16)); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	if err := m.Destroy(e.ID); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("destroy waited %v for the stalled download", elapsed)
	}
}
