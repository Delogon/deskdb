package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestAdminResetTwoFactorTalksToTheControlSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "adm")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	env := []string{"DESKDB_DATA_DIR=" + dir}
	var out bytes.Buffer

	if err := adminCommand(context.Background(), []string{"reset-2fa"}, env, &out); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("no e-mail address: %v", err)
	}
	if err := adminCommand(context.Background(), []string{"nope", "a@example.org"}, env, &out); err == nil {
		t.Fatal("an unknown subcommand was accepted")
	}
	err = adminCommand(context.Background(), []string{"reset-2fa", "a@example.org"}, env, &out)
	if err == nil || !strings.Contains(err.Error(), "no running server") {
		t.Fatalf("without a server: %v", err)
	}

	ln, err := net.Listen("unix", controlSocket(dir))
	if err != nil {
		t.Skip("no unix sockets here:", err)
	}
	var asked string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /admin/reset-2fa", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Email string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		asked = in.Email
		if in.Email == "nobody@example.org" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"no account has that e-mail address"}`))
			return
		}
		_, _ = w.Write([]byte(`{"email":"` + in.Email + `"}`))
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()

	out.Reset()
	if err := adminCommand(context.Background(), []string{"reset-2fa", " Ada@Example.org "}, env, &out); err != nil {
		t.Fatal(err)
	}
	if asked != " Ada@Example.org " || !strings.Contains(out.String(), "ada@example.org") {
		t.Fatalf("asked %q, printed %q", asked, out.String())
	}
	err = adminCommand(context.Background(), []string{"reset-2fa", "nobody@example.org"}, env, &out)
	if err == nil || !strings.Contains(err.Error(), "no account has that e-mail address") {
		t.Fatalf("an unknown account: %v", err)
	}
}
