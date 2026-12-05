package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// adminCommand is `deskdb admin reset-2fa <email>` (M5-S11): it removes the
// second factors, recovery codes and sessions of an account whose owner lost
// them, so that the person can sign in with the password and set new ones up.
// It talks to the running server over the control socket in the data
// directory, which only the server's own user can open; the server records
// the reset in the audit log.
func adminCommand(ctx context.Context, args, environ []string, stdout io.Writer) error {
	const usage = "usage: deskdb admin reset-2fa <email>"
	if len(args) != 2 || args[0] != "reset-2fa" || strings.TrimSpace(args[1]) == "" {
		return errors.New(usage)
	}
	dataDir := "data"
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, "DESKDB_DATA_DIR="); ok && strings.TrimSpace(v) != "" {
			dataDir = strings.TrimSpace(v)
		}
	}
	socket := controlSocket(dataDir)
	client := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}},
	}
	body, _ := json.Marshal(map[string]string{"email": args[1]})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://deskdb/admin/reset-2fa", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("admin: no running server answers at %s (is it running, with the same DESKDB_DATA_DIR?): %w", socket, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&e)
		return fmt.Errorf("admin: %s", cmpText(e.Error, resp.Status))
	}
	_, _ = fmt.Fprintf(stdout, "The second factors and sessions of %s were removed. They can sign in with their password and set up a new factor.\n", strings.ToLower(strings.TrimSpace(args[1])))
	return nil
}
