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

	"github.com/LiCHT-77/starcell/internal/env"
	"github.com/LiCHT-77/starcell/internal/httpapi"
	"github.com/LiCHT-77/starcell/internal/layerfs"
	"github.com/LiCHT-77/starcell/internal/network"
	"github.com/LiCHT-77/starcell/internal/runner"
)

func main() {
	root := flag.String("root", "/var/lib/starcell", "directory holding images, environments and snapshots")
	socket := flag.String("socket", "/run/starcell/starcelld.sock", "unix socket to listen on")
	fsName := flag.String("layerfs", "auto", "filesystem backend: auto|overlay|copy")
	runName := flag.String("runner", "auto", "process backend: auto|crun")
	netName := flag.String("network", "auto", "network backend: auto|nat|host")
	policy := env.DefaultPolicy()
	flag.DurationVar(&policy.ExecTimeout, "exec-timeout", policy.ExecTimeout,
		"default and ceiling for one command; 0 removes the bound")
	flag.DurationVar(&policy.TransferTimeout, "transfer-timeout", policy.TransferTimeout,
		"deadline for one file transfer; 0 removes the bound")
	flag.IntVar(&policy.MaxCommands, "max-commands", policy.MaxCommands,
		"commands running at once across every environment; 0 removes the bound")
	flag.Int64Var(&policy.DiskReserve, "disk-reserve", policy.DiskReserve,
		"free bytes on the state filesystem no environment may spend; 0 removes the bound")
	policy.MemoryBudget = env.MemoryBudget()
	flag.Int64Var(&policy.MemoryBudget, "memory-budget", policy.MemoryBudget,
		"memory the commands running at once may promise between them; 0 removes the bound")
	flag.Parse()

	fs, err := layerfs.Open(*fsName)
	if err != nil {
		log.Fatal(err)
	}
	nw, err := network.Open(*netName, filepath.Join(*root, "run"))
	if err != nil {
		log.Fatal(err)
	}
	run, err := runner.Open(*runName, filepath.Join(*root, "run"), nw)
	if err != nil {
		log.Fatal(err)
	}
	manager, err := env.NewManager(*root, fs, run, policy)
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

	server := &http.Server{Handler: httpapi.Handler(manager), ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
	}()

	isolation := run.Isolation()
	log.Printf("starcelld listening on %s (layerfs=%s runner=%s namespaces=%v network=%s seccomp=%s "+
		"maxCommands=%d memoryBudget=%d diskReserve=%d)",
		*socket, fs.Name(), run.Name(), isolation.Namespaces, isolation.Network, isolation.Seccomp,
		policy.MaxCommands, policy.MemoryBudget, policy.DiskReserve)
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("serve: %v", err)
	}
	<-stopped
	os.Remove(*socket)
}
