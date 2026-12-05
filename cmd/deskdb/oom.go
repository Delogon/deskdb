package main

import (
	"log/slog"

	"github.com/Delogon/deskdb/internal/kernel"
)

// oomScoreAdjTarget is the oom_score_adj the server asks for: high enough that
// the kernel's OOM killer picks the app, which restarts and loses nothing,
// before a PostgreSQL postmaster, whose death means crash recovery.
const oomScoreAdjTarget = 500

// preferAppForOOMKiller raises the server's own oom_score_adj (Linux only),
// logged once. Not being permitted is not an error.
func preferAppForOOMKiller(log *slog.Logger) {
	old, now, changed, err := kernel.RaiseOOMScoreAdj(oomScoreAdjTarget)
	switch {
	case err != nil:
		log.Debug("could not raise oom_score_adj; the kernel's default OOM preference stays", "error", err)
	case changed:
		log.Info("raised oom_score_adj so that the OOM killer prefers the app over PostgreSQL", "from", old, "to", now)
	}
}
