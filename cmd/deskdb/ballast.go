package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/diskguard"
	"github.com/Delogon/deskdb/internal/kernel"
)

// ballastCommand is `deskdb ballast release` and `deskdb ballast status`
// (M5-S08). Both talk to the running server over the control socket in the
// data directory, which only the server's own user can open. Releasing the
// ballast is the emergency action of the disk-full guard: it deletes the
// reserve file so that a full disk has room again.
func ballastCommand(ctx context.Context, args, environ []string, stdout io.Writer) error {
	if len(args) != 1 || (args[0] != "release" && args[0] != "status") {
		return errors.New("usage: deskdb ballast release | deskdb ballast status")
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
	method, path := http.MethodGet, "/ballast"
	if args[0] == "release" {
		method, path = http.MethodPost, "/ballast/release"
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://deskdb"+path, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("ballast: no running server answers at %s (is it running, with the same DESKDB_DATA_DIR?): %w", socket, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&e)
		return fmt.Errorf("ballast: %s", cmpText(e.Error, resp.Status))
	}
	var status diskguard.Status
	if args[0] == "release" {
		var out struct {
			diskguard.ReleaseResult
			Status diskguard.Status `json:"status"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			return fmt.Errorf("ballast: unreadable answer: %w", err)
		}
		status = out.Status
		if out.Released {
			_, _ = fmt.Fprintf(stdout, "The ballast file was released: %s are free again.\n", kernel.HumanBytes(out.FreedBytes))
		} else {
			_, _ = fmt.Fprintln(stdout, "There was no ballast file to release.")
		}
	} else if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		return fmt.Errorf("ballast: unreadable answer: %w", err)
	}
	printDiskStatus(stdout, status)
	if args[0] == "release" {
		_, _ = fmt.Fprintln(stdout, "\nWhat to do now:")
		for i, step := range diskguard.RecoverySteps {
			_, _ = fmt.Fprintf(stdout, "  %d. %s\n", i+1, step)
		}
	}
	return nil
}

func printDiskStatus(w io.Writer, s diskguard.Status) {
	mode := "accepting changes"
	if s.ReadOnly {
		mode = "READ-ONLY (changes are refused)"
	}
	_, _ = fmt.Fprintf(w, "\nDisk level: %s; the instance is %s.\n", s.Level, mode)
	for _, v := range s.Volumes {
		_, _ = fmt.Fprintf(w, "  %-22s %s free of %s (%s; warning below %s, critical below %s)\n",
			strings.Join(v.Names, ", "), kernel.HumanBytes(v.Free), kernel.HumanBytes(v.Total), v.LevelName,
			kernel.HumanBytes(v.WarningBytes), kernel.HumanBytes(v.CriticalBytes))
	}
	switch {
	case s.Ballast.Exists:
		_, _ = fmt.Fprintf(w, "  Ballast file: %s at %s\n", kernel.HumanBytes(s.Ballast.Bytes), s.Ballast.Path)
	case s.Ballast.Enabled:
		_, _ = fmt.Fprintln(w, "  Ballast file: none (made again when free space is above the warning line)")
	default:
		_, _ = fmt.Fprintln(w, "  Ballast file: not used on this volume")
	}
}
