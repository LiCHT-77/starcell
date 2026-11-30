package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"syscall"
	"time"

	"github.com/LiCHT-77/starcell/internal/env"
	"github.com/LiCHT-77/starcell/internal/fsroot"
	"github.com/LiCHT-77/starcell/internal/runner"
)

func Handler(m *env.Manager) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/info", func(w http.ResponseWriter, r *http.Request) {
		fs, run, isolation := m.Backends()
		images, err := m.Images()
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, http.StatusOK, map[string]any{
			"layerfs": fs, "runner": run, "isolation": isolation, "images": images,
		})
	})

	mux.HandleFunc("POST /v1/environments", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Image  string        `json:"image"`
			Limits runner.Limits `json:"limits"`
		}
		if !decode(w, r, &body) {
			return
		}
		e, err := m.Create(body.Image, body.Limits)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, http.StatusCreated, e)
	})

	mux.HandleFunc("GET /v1/environments", func(w http.ResponseWriter, r *http.Request) {
		list, err := m.List()
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, http.StatusOK, map[string]any{"environments": list})
	})

	mux.HandleFunc("GET /v1/environments/{id}", func(w http.ResponseWriter, r *http.Request) {
		e, err := m.Get(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, http.StatusOK, e)
	})

	mux.HandleFunc("DELETE /v1/environments/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := m.Destroy(r.PathValue("id")); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /v1/environments/{id}/exec", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Argv      []string          `json:"argv"`
			Cwd       string            `json:"cwd"`
			Env       map[string]string `json:"env"`
			Stdin     string            `json:"stdin"`
			TimeoutMs int               `json:"timeoutMs"`
		}
		if !decode(w, r, &body) {
			return
		}
		if len(body.Argv) == 0 {
			fail(w, fmt.Errorf("%w: argv is empty", env.ErrInvalid))
			return
		}
		result, err := m.Exec(r.Context(), r.PathValue("id"), runner.Command{
			Argv: body.Argv, Cwd: body.Cwd, Env: body.Env, Stdin: []byte(body.Stdin),
		}, time.Duration(body.TimeoutMs)*time.Millisecond)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, http.StatusOK, result)
	})

	mux.HandleFunc("POST /v1/environments/{id}/snapshots", func(w http.ResponseWriter, r *http.Request) {
		s, err := m.Capture(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, http.StatusCreated, s)
	})

	mux.HandleFunc("GET /v1/snapshots", func(w http.ResponseWriter, r *http.Request) {
		list, err := m.Snapshots()
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, http.StatusOK, map[string]any{"snapshots": list})
	})

	mux.HandleFunc("DELETE /v1/snapshots/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := m.DeleteSnapshot(r.PathValue("id")); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /v1/snapshots/{id}/clone", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Limits runner.Limits `json:"limits"`
		}
		if !decode(w, r, &body) {
			return
		}
		e, err := m.Clone(r.PathValue("id"), body.Limits)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, http.StatusCreated, e)
	})

	mux.HandleFunc("GET /v1/environments/{id}/files", func(w http.ResponseWriter, r *http.Request) {
		bound(w, m.TransferTimeout())
		f, err := m.Open(r.PathValue("id"), r.URL.Query().Get("path"))
		if err != nil {
			fail(w, err)
			return
		}
		defer f.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.FormatInt(f.Size, 10))
		io.Copy(w, f)
	})

	mux.HandleFunc("PUT /v1/environments/{id}/files", func(w http.ResponseWriter, r *http.Request) {
		bound(w, m.TransferTimeout())
		body := http.MaxBytesReader(w, r.Body, fsroot.MaxFileBytes)
		if err := m.WriteFile(r.PathValue("id"), r.URL.Query().Get("path"), body); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("DELETE /v1/environments/{id}/files", func(w http.ResponseWriter, r *http.Request) {
		if err := m.RemoveFile(r.PathValue("id"), r.URL.Query().Get("path")); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /v1/environments/{id}/files/list", func(w http.ResponseWriter, r *http.Request) {
		entries, err := m.ListDir(r.PathValue("id"), r.URL.Query().Get("path"))
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, http.StatusOK, map[string]any{"entries": entries})
	})

	return mux
}

// bound puts a deadline on the transfer of one file, which the environment is
// held for: a client that stalls then loses its grip on the environment instead
// of blocking a destroy for as long as it stays connected.
func bound(w http.ResponseWriter, d time.Duration) {
	if d <= 0 {
		return
	}
	rc := http.NewResponseController(w)
	deadline := time.Now().Add(d)
	rc.SetReadDeadline(deadline)
	rc.SetWriteDeadline(deadline)
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.Body == nil {
		return true
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_argument", err.Error())
		return false
	}
	return true
}

func ok(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	var tooBig *http.MaxBytesError
	switch {
	case errors.Is(err, env.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, env.ErrInvalid), errors.Is(err, syscall.EISDIR), errors.Is(err, syscall.ENOTDIR),
		errors.Is(err, syscall.EINVAL), errors.Is(err, syscall.ENXIO):
		writeError(w, http.StatusBadRequest, "invalid_argument", err.Error())
	case errors.Is(err, syscall.EFBIG), errors.As(err, &tooBig):
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", err.Error())
	case errors.Is(err, env.ErrInUse):
		writeError(w, http.StatusConflict, "in_use", err.Error())
	case errors.Is(err, env.ErrNoSpace), errors.Is(err, syscall.ENOSPC):
		writeError(w, http.StatusInsufficientStorage, "no_space", err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "timeout", err.Error())
	case errors.Is(err, context.Canceled):
		writeError(w, 499, "canceled", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	ok(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}
