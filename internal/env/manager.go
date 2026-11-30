package env

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/LiCHT-77/starcell/internal/fsroot"
	"github.com/LiCHT-77/starcell/internal/layerfs"
	"github.com/LiCHT-77/starcell/internal/runner"
)

var ErrInUse = errors.New("in use")

type Manager struct {
	root   string
	fs     layerfs.FS
	run    runner.Runner
	mu     sync.Mutex
	open   map[string]int
	guards map[string]*guard
	// refs orders the operations that read or write the reference edges between
	// env.json and snapshot.json against each other.
	refs sync.Mutex
}

type guard struct {
	rw    sync.RWMutex
	users int
}

func NewManager(root string, fs layerfs.FS, run runner.Runner) (*Manager, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	for _, dir := range []string{"images", "environments", "snapshots"} {
		if err := os.MkdirAll(filepath.Join(abs, dir), 0o755); err != nil {
			return nil, err
		}
	}
	return &Manager{root: abs, fs: fs, run: run, open: map[string]int{}, guards: map[string]*guard{}}, nil
}

func (m *Manager) Backends() (fs string, run string, isolation runner.Isolation) {
	return m.fs.Name(), m.run.Name(), m.run.Isolation()
}

func (m *Manager) Images() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(m.root, "images"))
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

func (m *Manager) Create(image string, limits runner.Limits) (Environment, error) {
	if err := validName("image", image); err != nil {
		return Environment{}, err
	}
	if _, err := os.Stat(filepath.Join(m.root, "images", image)); err != nil {
		return Environment{}, fmt.Errorf("%w: image %q", ErrNotFound, image)
	}
	e, err := m.record(image, "", []string{filepath.Join("images", image)}, limits)
	if err != nil {
		return Environment{}, err
	}
	return m.warm(e)
}

func (m *Manager) Clone(snapshotID string, limits runner.Limits) (Environment, error) {
	m.refs.Lock()
	snap, err := m.Snapshot(snapshotID)
	if err != nil {
		m.refs.Unlock()
		return Environment{}, err
	}
	e, err := m.record(snap.Image, snap.ID, append(append([]string{}, snap.Lower...), snap.Diff), limits)
	m.refs.Unlock()
	if err != nil {
		return Environment{}, err
	}
	return m.warm(e)
}

func (m *Manager) record(image, parent string, lower []string, limits runner.Limits) (Environment, error) {
	e := Environment{
		ID:        newID("env"),
		Image:     image,
		Parent:    parent,
		Lower:     lower,
		Limits:    limits,
		CreatedAt: time.Now().UTC(),
	}
	if err := writeJSON(m.metaPath(e.ID), e); err != nil {
		return Environment{}, err
	}
	return e, nil
}

func (m *Manager) warm(e Environment) (Environment, error) {
	_, release, err := m.use(e)
	if err != nil {
		os.RemoveAll(m.envDir(e.ID))
		return Environment{}, err
	}
	release()
	return e, nil
}

func (m *Manager) Get(id string) (Environment, error) {
	if err := validName("environment", id); err != nil {
		return Environment{}, err
	}
	var e Environment
	if err := readJSON(m.metaPath(id), &e); err != nil {
		return Environment{}, err
	}
	return e, nil
}

func (m *Manager) List() ([]Environment, error) {
	entries, err := os.ReadDir(filepath.Join(m.root, "environments"))
	if err != nil {
		return nil, err
	}
	out := []Environment{}
	for _, entry := range entries {
		e, err := m.Get(entry.Name())
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalid) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (m *Manager) Destroy(id string) error {
	defer m.exclusive(id)()
	e, err := m.Get(id)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fs.Release(m.layers(e)); err != nil {
		return err
	}
	return os.RemoveAll(m.envDir(id))
}

func (m *Manager) Exec(ctx context.Context, id string, cmd runner.Command) (runner.Result, error) {
	defer m.shared(id)()
	e, err := m.Get(id)
	if err != nil {
		return runner.Result{}, err
	}
	root, release, err := m.use(e)
	if err != nil {
		return runner.Result{}, err
	}
	defer release()
	if cmd.Env == nil {
		cmd.Env = map[string]string{
			"PATH": "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
			"HOME": "/root",
			"TERM": "xterm-256color",
		}
	}
	return m.run.Run(ctx, runner.Spec{ID: e.ID, Root: root, Limits: e.Limits}, cmd)
}

func (m *Manager) Capture(id string) (Snapshot, error) {
	defer m.exclusive(id)()
	e, err := m.Get(id)
	if err != nil {
		return Snapshot{}, err
	}
	_, release, err := m.use(e)
	if err != nil {
		return Snapshot{}, err
	}
	defer release()
	m.refs.Lock()
	defer m.refs.Unlock()
	s := Snapshot{
		ID:            newID("snap"),
		EnvironmentID: e.ID,
		Image:         e.Image,
		Lower:         e.Lower,
		CreatedAt:     time.Now().UTC(),
	}
	s.Diff = filepath.Join("snapshots", s.ID, "diff")
	if err := m.fs.Capture(m.layers(e), filepath.Join(m.root, s.Diff)); err != nil {
		os.RemoveAll(m.snapshotDir(s.ID))
		return Snapshot{}, err
	}
	if err := writeJSON(m.snapshotMetaPath(s.ID), s); err != nil {
		os.RemoveAll(m.snapshotDir(s.ID))
		return Snapshot{}, err
	}
	return s, nil
}

func (m *Manager) Snapshot(id string) (Snapshot, error) {
	if err := validName("snapshot", id); err != nil {
		return Snapshot{}, err
	}
	var s Snapshot
	if err := readJSON(m.snapshotMetaPath(id), &s); err != nil {
		return Snapshot{}, err
	}
	return s, nil
}

func (m *Manager) Snapshots() ([]Snapshot, error) {
	entries, err := os.ReadDir(filepath.Join(m.root, "snapshots"))
	if err != nil {
		return nil, err
	}
	out := []Snapshot{}
	for _, entry := range entries {
		s, err := m.Snapshot(entry.Name())
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalid) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

// DeleteSnapshot frees a snapshot's diff unless an environment or another
// snapshot still reads that diff as a lower layer.
func (m *Manager) DeleteSnapshot(id string) error {
	m.refs.Lock()
	defer m.refs.Unlock()
	s, err := m.Snapshot(id)
	if err != nil {
		return err
	}
	environments, err := m.List()
	if err != nil {
		return err
	}
	for _, e := range environments {
		if slices.Contains(e.Lower, s.Diff) {
			return fmt.Errorf("%w: snapshot %s is a lower layer of environment %s", ErrInUse, id, e.ID)
		}
	}
	snapshots, err := m.Snapshots()
	if err != nil {
		return err
	}
	for _, other := range snapshots {
		if slices.Contains(other.Lower, s.Diff) {
			return fmt.Errorf("%w: snapshot %s is a lower layer of snapshot %s", ErrInUse, id, other.ID)
		}
	}
	return os.RemoveAll(m.snapshotDir(id))
}

type DirEntry struct {
	Name  string `json:"name"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	Mode  string `json:"mode"`
	Mtime string `json:"mtime"`
}

func (m *Manager) ReadFile(id, guest string) ([]byte, error) {
	root, release, err := m.useID(id)
	if err != nil {
		return nil, err
	}
	defer release()
	data, err := fsroot.ReadFile(root, guest)
	return data, fileError(guest, err)
}

func (m *Manager) WriteFile(id, guest string, data []byte) error {
	root, release, err := m.useID(id)
	if err != nil {
		return err
	}
	defer release()
	return fileError(guest, fsroot.WriteFile(root, guest, data))
}

func (m *Manager) RemoveFile(id, guest string) error {
	root, release, err := m.useID(id)
	if err != nil {
		return err
	}
	defer release()
	return fileError(guest, fsroot.RemoveAll(root, guest))
}

func (m *Manager) ListDir(id, guest string) ([]DirEntry, error) {
	root, release, err := m.useID(id)
	if err != nil {
		return nil, err
	}
	defer release()
	entries, err := fsroot.ReadDir(root, guest)
	if err != nil {
		return nil, fileError(guest, err)
	}
	out := make([]DirEntry, 0, len(entries))
	for _, info := range entries {
		out = append(out, DirEntry{
			Name:  info.Name(),
			Dir:   info.IsDir(),
			Size:  info.Size(),
			Mode:  info.Mode().String(),
			Mtime: info.ModTime().UTC().Format(time.RFC3339),
		})
	}
	return out, nil
}

func fileError(guest string, err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrNotFound, guest)
	}
	return err
}

// use mounts the environment's filesystem for the duration of one operation, so
// an environment that nothing is running holds no mount.
func (m *Manager) use(e Environment) (root string, release func(), err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	layers := m.layers(e)
	root, err = m.fs.Materialize(layers)
	if err != nil {
		return "", nil, err
	}
	m.open[e.ID]++
	return root, func() { m.done(e) }, nil
}

func (m *Manager) useID(id string) (string, func(), error) {
	unguard := m.shared(id)
	e, err := m.Get(id)
	if err != nil {
		unguard()
		return "", nil, err
	}
	root, release, err := m.use(e)
	if err != nil {
		unguard()
		return "", nil, err
	}
	return root, func() { release(); unguard() }, nil
}

// An operation that needs both takes the environment guard before m.refs.
func (m *Manager) shared(id string) func()    { return m.acquire(id, false) }
func (m *Manager) exclusive(id string) func() { return m.acquire(id, true) }

func (m *Manager) acquire(id string, write bool) func() {
	m.mu.Lock()
	g := m.guards[id]
	if g == nil {
		g = &guard{}
		m.guards[id] = g
	}
	g.users++
	m.mu.Unlock()
	if write {
		g.rw.Lock()
	} else {
		g.rw.RLock()
	}
	return func() {
		if write {
			g.rw.Unlock()
		} else {
			g.rw.RUnlock()
		}
		m.mu.Lock()
		if g.users--; g.users == 0 {
			delete(m.guards, id)
		}
		m.mu.Unlock()
	}
}

func (m *Manager) done(e Environment) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.open[e.ID]--
	if m.open[e.ID] > 0 {
		return
	}
	delete(m.open, e.ID)
	m.fs.Release(m.layers(e))
}

func (m *Manager) envDir(id string) string      { return filepath.Join(m.root, "environments", id) }
func (m *Manager) metaPath(id string) string    { return filepath.Join(m.envDir(id), "env.json") }
func (m *Manager) snapshotDir(id string) string { return filepath.Join(m.root, "snapshots", id) }
func (m *Manager) snapshotMetaPath(id string) string {
	return filepath.Join(m.snapshotDir(id), "snapshot.json")
}

func (m *Manager) layers(e Environment) layerfs.Layers {
	dir := m.envDir(e.ID)
	lower := make([]string, 0, len(e.Lower))
	for _, l := range e.Lower {
		lower = append(lower, filepath.Join(m.root, l))
	}
	return layerfs.Layers{
		StateDir: dir,
		Lower:    lower,
		Upper:    filepath.Join(dir, "upper"),
		Work:     filepath.Join(dir, "work"),
		Merged:   filepath.Join(dir, "merged"),
	}
}
