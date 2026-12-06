package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/tlsserve"
)

// startTLS turns on the built-in HTTPS (M5-S16, DESKDB_TLS=auto or file). It
// opens the HTTPS listener, makes the plain listener (plain, started by the
// caller afterwards) redirect to it, and returns the HTTPS server for the
// shutdown. With DESKDB_TLS=off it does nothing and returns nil.
func startTLS(ctx context.Context, cfg *kernel.Config, log *slog.Logger, keyring *secrets.Keyring,
	raiser alerts.Raiser, plain *http.Server, app http.Handler, serveErr chan<- error) (*http.Server, error) {
	if !cfg.TLS.Enabled() {
		return nil, nil
	}
	ts, err := tlsserve.New(tlsserve.Options{
		Config: cfg.TLS, Origin: cfg.PublicOrigin, DataDir: cfg.DataDir,
		Keyring: keyring, Alerts: raiser, Log: kernel.Module(log, "tls"),
	})
	if err != nil {
		return nil, fmt.Errorf("built-in HTTPS: %w", err)
	}
	ln, err := ts.Listen()
	if err != nil {
		return nil, err
	}
	srv := ts.HTTPServer(app)
	plain.Handler = ts.PlainHandler(app)
	log.Info("built-in HTTPS", "mode", cfg.TLS.Mode, "addr", ln.Addr().String(),
		"redirect_from", cfg.Addr, "public_origin", cfg.PublicOrigin)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- fmt.Errorf("https: %w", err)
		}
	}()
	ts.Start(ctx)
	return srv, nil
}
