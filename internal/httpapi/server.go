package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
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
		ctx := r.Context()
		if body.TimeoutMs > 0 {
			timed, cancel := context.WithTimeout(ctx, time.Duration(body.TimeoutMs)*time.Millisecond)
			defer cancel()
			ctx = timed
		}
		result, err := m.Exec(ctx, r.PathValue("id"), runner.Command{
			Argv: body.Argv, Cwd: body.Cwd, Env: body.Env, Stdin: []byte(body.Stdin),
		})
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
		data, err := m.ReadFile(r.PathValue("id"), r.URL.Query().Get("path"))
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(data)
	})

	mux.HandleFunc("PUT /v1/environments/{id}/files", func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, fsroot.MaxFileBytes))
		if err != nil {
			fail(w, err)
			return
		}
		if err := m.WriteFile(r.PathValue("id"), r.URL.Query().Get("path"), data); err != nil {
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
	case errors.Is(err, env.ErrInvalid), errors.Is(err, syscall.EISDIR), errors.Is(err, syscall.ENOTDIR):
		writeError(w, http.StatusBadRequest, "invalid_argument", err.Error())
	case errors.Is(err, syscall.EFBIG), errors.As(err, &tooBig):
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", err.Error())
	case errors.Is(err, env.ErrInUse):
		writeError(w, http.StatusConflict, "in_use", err.Error())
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
