package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/kernel"
)

// controlSocket is the Unix socket of the running server, in the data
// directory. Whoever can open it is the server's own user, who may change the
// log levels anyway.
func controlSocket(dataDir string) string { return filepath.Join(dataDir, "deskdb.sock") }

// maxSocketPath is a safe length for a Unix socket path on Linux and macOS.
const maxSocketPath = 100

// startControl serves the control socket. It returns nil, after logging why,
// when the socket cannot be made: the server runs without it.
func startControl(cfg *kernel.Config, ops *admin.Ops, log *slog.Logger) *http.Server {
	path := controlSocket(cfg.DataDir)
	if len(path) > maxSocketPath {
		log.Warn("the control socket path is too long; `deskdb loglevel`, `kit`, `ballast` and `admin reset-2fa` will not work", "path", path)
		return nil
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		log.Warn("cannot make the data directory for the control socket", "err", err)
		return nil
	}
	_ = os.Remove(path) // left behind by a server that did not stop cleanly
	ln, err := net.Listen("unix", path)
	if err != nil {
		log.Warn("cannot open the control socket; `deskdb loglevel`, `kit`, `ballast` and `admin reset-2fa` will not work", "path", path, "err", err)
		return nil
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		log.Warn("cannot restrict the control socket", "err", err)
		return nil
	}
	srv := &http.Server{Handler: ops.ControlHandler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Warn("control socket stopped", "err", err)
		}
	}()
	return srv
}

// logLevel is `deskdb loglevel [LEVEL] [MODULE=LEVEL ...]`: it shows, or
// changes, the log levels of the running server. The change lasts until the
// server restarts.
func logLevel(args, environ []string, stdout io.Writer) error {
	dataDir := "data"
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, "DESKDB_DATA_DIR="); ok && strings.TrimSpace(v) != "" {
			dataDir = strings.TrimSpace(v)
		}
	}
	change := admin.LogLevelChange{}
	for _, arg := range args {
		if module, level, ok := strings.Cut(arg, "="); ok {
			if change.Modules == nil {
				change.Modules = map[string]string{}
			}
			change.Modules[module] = level
			continue
		}
		if change.Global != nil {
			return errors.New("loglevel: give the global level once")
		}
		level := arg
		change.Global = &level
	}

	socket := controlSocket(dataDir)
	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}},
	}
	var req *http.Request
	var err error
	if change.Global == nil && len(change.Modules) == 0 {
		req, err = http.NewRequest(http.MethodGet, "http://deskdb/loglevel", nil)
	} else {
		body, _ := json.Marshal(change)
		req, err = http.NewRequest(http.MethodPut, "http://deskdb/loglevel", bytes.NewReader(body))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
		}
	}
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("loglevel: no running server answers at %s (is it running, with the same DESKDB_DATA_DIR?): %w", socket, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&e)
		return fmt.Errorf("loglevel: %s", cmpText(e.Error, resp.Status))
	}
	var state admin.LogLevelState
	if err := json.NewDecoder(resp.Body).Decode(&state); err != nil {
		return fmt.Errorf("loglevel: unreadable answer: %w", err)
	}
	_, _ = fmt.Fprintf(stdout, "global  %s (at start: %s)\n", state.Global, state.Start)
	for _, m := range state.Modules {
		note := ""
		if m.Own {
			note = "  (own level)"
		}
		_, _ = fmt.Fprintf(stdout, "%-14s %s%s\n", m.Name, m.Level, note)
	}
	return nil
}

func cmpText(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
