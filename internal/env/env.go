package env

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/LiCHT-77/starcell/internal/runner"
)

var (
	ErrNotFound = errors.New("not found")
	ErrInvalid  = errors.New("invalid argument")
)

// Environment is the whole persisted state of one agent workspace. It exists
// without any process running: commands get a process only while they run.
type Environment struct {
	ID        string        `json:"id"`
	Image     string        `json:"image"`
	Parent    string        `json:"parent,omitempty"`
	Lower     []string      `json:"lower"`
	Limits    runner.Limits `json:"limits"`
	CreatedAt time.Time     `json:"createdAt"`
}

type Snapshot struct {
	ID            string    `json:"id"`
	EnvironmentID string    `json:"environmentId"`
	Image         string    `json:"image"`
	Lower         []string  `json:"lower"`
	Diff          string    `json:"diff"`
	CreatedAt     time.Time `json:"createdAt"`
}

var namePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

func validName(kind, name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("%w: %s %q", ErrInvalid, kind, name)
	}
	return nil
}

func newID(prefix string) string {
	b := make([]byte, 6)
	rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}
