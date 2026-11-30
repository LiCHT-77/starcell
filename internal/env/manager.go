package env

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/LiCHT-77/asterism/internal/layerfs"
	"github.com/LiCHT-77/asterism/internal/runner"
)

type Manager struct {
	root string
	fs   layerfs.FS
	run  runner.Runner
	mu   sync.Mutex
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
	return &Manager{root: abs, fs: fs, run: run}, nil
}

func (m *Manager) Backends() (fs string, run string, isolated bool) {
	return m.fs.Name(), m.run.Name(), m.run.Isolated()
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
	return m.create(image, "", []string{filepath.Join("images", image)}, limits)
}

func (m *Manager) Clone(snapshotID string, limits runner.Limits) (Environment, error) {
	snap, err := m.Snapshot(snapshotID)
	if err != nil {
		return Environment{}, err
	}
	return m.create(snap.Image, snap.ID, append(append([]string{}, snap.Lower...), snap.Diff), limits)
}

func (m *Manager) create(image, parent string, lower []string, limits runner.Limits) (Environment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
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
	if _, err := m.fs.Materialize(m.layers(e)); err != nil {
		os.RemoveAll(m.envDir(e.ID))
		return Environment{}, err
	}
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
	e, err := m.Get(id)
	if err != nil {
		return runner.Result{}, err
	}
	root, err := m.fs.Materialize(m.layers(e))
	if err != nil {
		return runner.Result{}, err
	}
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
	e, err := m.Get(id)
	if err != nil {
		return Snapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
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

// HostPath resolves a path inside the environment to a host path, rejecting
// anything that would escape the environment root.
func (m *Manager) HostPath(id, guest string) (string, error) {
	e, err := m.Get(id)
	if err != nil {
		return "", err
	}
	root, err := m.fs.Materialize(m.layers(e))
	if err != nil {
		return "", err
	}
	host := filepath.Join(root, filepath.Join("/", filepath.Clean(guest)))
	if host != root && !strings.HasPrefix(host, root+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: path %q escapes the environment", ErrInvalid, guest)
	}
	return host, nil
}

type DirEntry struct {
	Name  string `json:"name"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	Mode  string `json:"mode"`
	Mtime string `json:"mtime"`
}

func (m *Manager) ReadFile(id, guest string) ([]byte, error) {
	host, err := m.HostPath(id, guest)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(host)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, guest)
	}
	return data, err
}

func (m *Manager) WriteFile(id, guest string, data []byte) error {
	host, err := m.HostPath(id, guest)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(host), 0o755); err != nil {
		return err
	}
	return os.WriteFile(host, data, 0o644)
}

func (m *Manager) RemoveFile(id, guest string) error {
	host, err := m.HostPath(id, guest)
	if err != nil {
		return err
	}
	err = os.RemoveAll(host)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrNotFound, guest)
	}
	return err
}

func (m *Manager) ListDir(id, guest string) ([]DirEntry, error) {
	host, err := m.HostPath(id, guest)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(host)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, guest)
	}
	if err != nil {
		return nil, err
	}
	out := make([]DirEntry, 0, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		out = append(out, DirEntry{
			Name:  entry.Name(),
			Dir:   entry.IsDir(),
			Size:  info.Size(),
			Mode:  info.Mode().String(),
			Mtime: info.ModTime().UTC().Format(time.RFC3339),
		})
	}
	return out, nil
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
