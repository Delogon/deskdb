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

// kitCommand is `deskdb kit show` and `deskdb kit rotate` (M5-S03). Both talk
// to the running server over the control socket in the data directory, which
// only the server's own user can open. The kit holds the secret key and the
// recovery key: it goes to standard output only, never to a log.
func kitCommand(ctx context.Context, args, environ []string, stdout io.Writer) error {
	if len(args) != 1 || (args[0] != "show" && args[0] != "rotate") {
		return errors.New("usage: deskdb kit show | deskdb kit rotate")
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
	method, path := http.MethodGet, "/kit"
	if args[0] == "rotate" {
		method, path = http.MethodPost, "/kit/rotate"
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://deskdb"+path, bytes.NewReader(nil))
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("kit: no running server answers at %s (is it running, with the same DESKDB_DATA_DIR?): %w", socket, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&e)
		return fmt.Errorf("kit: %s", cmpText(e.Error, resp.Status))
	}
	var out struct {
		Kit struct {
			Text string `json:"text"`
		} `json:"kit"`
		Confirmed bool `json:"confirmed"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return fmt.Errorf("kit: unreadable answer: %w", err)
	}
	_, _ = fmt.Fprint(stdout, out.Kit.Text)
	if !strings.HasSuffix(out.Kit.Text, "\n") {
		_, _ = fmt.Fprintln(stdout)
	}
	if args[0] == "rotate" {
		_, _ = fmt.Fprintln(stdout, "\nA new recovery key was made. Save this kit, then confirm it with its check code in the admin panel.")
		_, _ = fmt.Fprintln(stdout, "Archives made before this change need the earlier kit.")
	}
	return nil
}
