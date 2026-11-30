package env

import (
	"context"
	"fmt"
	"sync/atomic"
	"syscall"
	"time"
)

// Nothing bounds how much one environment writes, so the reserve is what the
// others and the daemon's own metadata are kept alive by.
const spaceInterval = 250 * time.Millisecond

// space refuses the work that writes when the free space on the state
// filesystem is down to the reserve.
func (m *Manager) space() error {
	if m.policy.DiskReserve <= 0 {
		return nil
	}
	free, err := freeBytes(m.root)
	if err != nil {
		return err
	}
	if free < m.policy.DiskReserve {
		return fmt.Errorf("%w: %d bytes left on %s, below the %d held in reserve",
			ErrNoSpace, free, m.root, m.policy.DiskReserve)
	}
	return nil
}

// spaceWatch interrupts a command that eats into the reserve while it runs, and
// says that this is what happened to it: a command cancelled for running out of
// room looks the same as any other otherwise.
type spaceWatch struct {
	breached atomic.Bool
	stop     func()
}

func (m *Manager) watchSpace(ctx context.Context) (context.Context, *spaceWatch) {
	if m.policy.DiskReserve <= 0 {
		return ctx, &spaceWatch{stop: func() {}}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	w := &spaceWatch{stop: func() { close(done); cancel() }}
	go func() {
		ticker := time.NewTicker(spaceInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				if m.space() != nil {
					w.breached.Store(true)
					cancel()
					return
				}
			}
		}
	}()
	return ctx, w
}

func freeBytes(path string) (int64, error) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(path, &fs); err != nil {
		return 0, err
	}
	return int64(fs.Bavail) * int64(fs.Bsize), nil
}
