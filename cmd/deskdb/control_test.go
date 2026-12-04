package main

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/admin"
)

func TestLoglevelCommandTalksToTheControlSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "dsk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "deskdb.sock"))
	if err != nil {
		t.Fatal(err)
	}
	var got admin.LogLevelChange
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			_ = json.NewDecoder(r.Body).Decode(&got)
		}
		_ = json.NewEncoder(w).Encode(admin.LogLevelState{
			Global: "debug", Start: "info", Modules: []admin.ModuleLevel{{Name: "jobs", Level: "error", Own: true}},
		})
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	var out bytes.Buffer
	env := []string{"DESKDB_DATA_DIR=" + dir}
	if err := logLevel([]string{"debug", "jobs=error", "mail=default"}, env, &out); err != nil {
		t.Fatal(err)
	}
	if got.Global == nil || *got.Global != "debug" || got.Modules["jobs"] != "error" || got.Modules["mail"] != "default" {
		t.Fatalf("the server received %+v", got)
	}
	if !strings.Contains(out.String(), "global  debug") || !strings.Contains(out.String(), "jobs") {
		t.Fatalf("output %q", out.String())
	}

	// Without a server the command says so.
	if err := logLevel(nil, []string{"DESKDB_DATA_DIR=" + t.TempDir()}, &out); err == nil || !strings.Contains(err.Error(), "no running server") {
		t.Fatalf("error %v", err)
	}
}
