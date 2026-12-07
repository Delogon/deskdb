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

func TestBallastNeedsTheControlSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "ballast")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	var out bytes.Buffer
	err = ballastCommand(context.Background(), []string{"release"}, []string{"DESKDB_DATA_DIR=" + dir}, &out)
	if err == nil || !strings.Contains(err.Error(), "no running server") {
		t.Fatalf("release without a server: %v", err)
	}
	if err := ballastCommand(context.Background(), []string{"nope"}, nil, &out); err == nil {
		t.Fatal("an unknown subcommand was accepted")
	}
}

func TestBallastReleasePrintsTheRecoverySteps(t *testing.T) {
	dir, err := os.MkdirTemp("", "ballast")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	ln, err := net.Listen("unix", controlSocket(dir))
	if err != nil {
		t.Skip("no unix sockets here:", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /ballast/release", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"released":true,"freedBytes":1073741824,"status":{"level":"critical","readOnly":true,` +
			`"volumes":[{"names":["data"],"path":"/d","freeBytes":900000000,"totalBytes":10000000000,"level":"critical","warningBytes":1000000000,"criticalBytes":500000000}],` +
			`"ballast":{"enabled":true,"exists":false}}}`))
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()

	var out bytes.Buffer
	if err := ballastCommand(context.Background(), []string{"release"}, []string{"DESKDB_DATA_DIR=" + dir}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"1.0 GiB are free again", "READ-ONLY", "What to do now:", "ends by itself"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the output lacks %q:\n%s", want, out.String())
		}
	}
}
