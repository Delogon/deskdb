package main

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestKitShowNeedsTheControlSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "kit")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	var out bytes.Buffer
	err = kitCommand(context.Background(), []string{"show"}, []string{"DESKDB_DATA_DIR=" + dir}, &out)
	if err == nil || !strings.Contains(err.Error(), "no running server") {
		t.Fatalf("kit show without a server: %v", err)
	}
	if out.Len() != 0 {
		t.Fatal("kit show printed something without a server")
	}
	if err := kitCommand(context.Background(), []string{"nope"}, nil, &out); err == nil {
		t.Fatal("an unknown subcommand was accepted")
	}
}

func TestKitShowAndRotatePrintTheKitFromTheSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "kit")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	ln, err := net.Listen("unix", controlSocket(dir))
	if err != nil {
		t.Skip("no unix sockets here:", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /kit", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"kit":{"text":"Recovery key: deskdb-rk1-x\n"},"confirmed":true}`))
	})
	mux.HandleFunc("POST /kit/rotate", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"kit":{"text":"Recovery key: deskdb-rk1-y\n"},"confirmed":false}`))
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()

	env := []string{"DESKDB_DATA_DIR=" + dir}
	var out bytes.Buffer
	if err := kitCommand(context.Background(), []string{"show"}, env, &out); err != nil || out.String() != "Recovery key: deskdb-rk1-x\n" {
		t.Fatalf("show: %q %v", out.String(), err)
	}
	out.Reset()
	if err := kitCommand(context.Background(), []string{"rotate"}, env, &out); err != nil ||
		!strings.Contains(out.String(), "deskdb-rk1-y") || !strings.Contains(out.String(), "earlier kit") {
		t.Fatalf("rotate: %q %v", out.String(), err)
	}
}
