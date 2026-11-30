package env

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
)

// MemoryBudget is the memory the commands of this daemon may promise between
// them. The daemon's own cgroup is the answer that holds wherever it runs: under
// an orchestrator it is the allocation, which is what gets killed when the
// commands together ask for more than it has. It is 0 where nothing says, and
// the daemon then bounds the commands by count alone.
func MemoryBudget() int64 {
	if limit, ok := readLimit("/sys/fs/cgroup/memory.max"); ok {
		return limit
	}
	if limit, ok := readLimit("/sys/fs/cgroup/memory/memory.limit_in_bytes"); ok {
		return limit
	}
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		fields := strings.Fields(s.Text())
		if len(fields) == 3 && fields[0] == "MemTotal:" {
			total, err := strconv.ParseInt(fields[1], 10, 64)
			if err != nil {
				return 0
			}
			return total * 1024
		}
	}
	return 0
}

// readLimit reads one cgroup limit. Both versions write a value meaning "no
// limit" rather than leaving the file out: v2 the word max, v1 a number near
// the top of an int64.
func readLimit(path string) (int64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	text := strings.TrimSpace(string(data))
	if text == "max" {
		return 0, false
	}
	limit, err := strconv.ParseInt(text, 10, 64)
	if err != nil || limit <= 0 || limit > 1<<60 {
		return 0, false
	}
	return limit, true
}

// memory is the admission gate. MaxCommands bounds how many commands run at
// once, which says nothing about how much memory they are allowed between them:
// the bound that matters is the one the orchestrator kills the daemon over.
type memory struct {
	mu     sync.Mutex
	used   int64
	budget int64
	freed  chan struct{}
}

func newMemory(budget int64) *memory {
	return &memory{budget: budget, freed: make(chan struct{})}
}

// reserve holds the memory one command is allowed to use until it ends. A
// command waits for the room it needs, so a burst of them queues instead of
// bringing the daemon down with it, and gives up on its own deadline.
func (m *memory) reserve(ctx context.Context, need int64) (func(), error) {
	if m.budget <= 0 || need <= 0 {
		return func() {}, nil
	}
	if need > m.budget {
		return nil, fmt.Errorf("%w: the command asks for %d bytes of memory, more than the %d this daemon has",
			ErrInvalid, need, m.budget)
	}
	for {
		m.mu.Lock()
		if m.used+need <= m.budget {
			m.used += need
			m.mu.Unlock()
			return func() { m.release(need) }, nil
		}
		freed := m.freed
		m.mu.Unlock()
		select {
		case <-freed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (m *memory) release(need int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.used -= need
	close(m.freed)
	m.freed = make(chan struct{})
}
