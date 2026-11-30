package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/LiCHT-77/asterism/internal/env"
	"github.com/LiCHT-77/asterism/internal/httpapi"
	"github.com/LiCHT-77/asterism/internal/layerfs"
	"github.com/LiCHT-77/asterism/internal/runner"
)

func main() {
	root := flag.String("root", "/var/lib/asterism", "directory holding images, environments and snapshots")
	socket := flag.String("socket", "/run/asterism/asterismd.sock", "unix socket to listen on")
	fsName := flag.String("layerfs", "auto", "filesystem backend: auto|overlay|copy")
	runName := flag.String("runner", "auto", "process backend: auto|crun|exec")
	flag.Parse()

	fs, err := layerfs.Open(*fsName)
	if err != nil {
		log.Fatalf("layerfs: %v", err)
	}
	run, err := runner.Open(*runName)
	if err != nil {
		log.Fatalf("runner: %v", err)
	}
	manager, err := env.NewManager(*root, fs, run)
	if err != nil {
		log.Fatalf("manager: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(*socket), 0o755); err != nil {
		log.Fatalf("socket dir: %v", err)
	}
	if err := os.Remove(*socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Fatalf("stale socket: %v", err)
	}
	listener, err := net.Listen("unix", *socket)
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	if err := os.Chmod(*socket, 0o600); err != nil {
		log.Fatalf("chmod socket: %v", err)
	}

	server := &http.Server{Handler: httpapi.Handler(manager)}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
	}()

	log.Printf("asterismd listening on %s (layerfs=%s runner=%s isolated=%t)",
		*socket, fs.Name(), run.Name(), run.Isolated())
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("serve: %v", err)
	}
	os.Remove(*socket)
}
