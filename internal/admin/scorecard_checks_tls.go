package admin

import (
	"context"
	"fmt"
	"time"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tlsserve"
)

// tlsChecks are the checks of M5-S16 (built-in HTTPS). builtinChecks adds
// them after the two HTTPS rows of coreChecks.
func tlsChecks() []Check {
	return []Check{{
		ID: "tls_certificate", Title: "Built-in HTTPS certificate is valid and renewing",
		Why: "With DESKDB_TLS on, DeskDB itself serves HTTPS. A certificate that expires without renewal locks every browser out.",
		Fix: ScorecardFix{Setting: "DESKDB_TLS"}, Run: checkTLSCertificate,
	}}
}

func checkTLSCertificate(ctx context.Context, env *CheckEnv) (Result, error) {
	mode := env.Cfg.TLS.Mode
	if !env.Cfg.TLS.Enabled() {
		return res(StatusSkipped, "off", "Built-in HTTPS is off (DESKDB_TLS=off): TLS ends at your reverse proxy, see the first two checks.")
	}
	srv := tlsserve.Current()
	if srv == nil {
		return res(StatusSkipped, "offline", "Only a running server can tell; open the setup scorecard in the admin panel.")
	}
	st := srv.Status(ctx)
	lastError := st.LastError
	if !st.HasCert {
		return res(StatusFailing, "no_cert", fmt.Sprintf("No certificate for %s yet (DESKDB_TLS=%s). %s", st.Host, mode, lastErrorText(lastError)), string(mode), st.Host, lastError)
	}
	days := int(st.NotAfter.Sub(env.now()).Hours() / 24)
	if st.NotAfter.Sub(env.now()) <= tlsserve.AlertWithin {
		return res(StatusFailing, "expiring", fmt.Sprintf("The certificate for %s expires on %s (%d days) and has not been renewed. %s",
			st.Host, st.NotAfter.Format(time.DateOnly), days, lastErrorText(lastError)), string(mode), st.Host, st.NotAfter.Format(time.DateOnly), days, lastError)
	}
	if mode == kernel.TLSFile && lastError != "" {
		return res(StatusWarning, "reload_failed", fmt.Sprintf("The certificate files changed but cannot be used, the old certificate stays in use: %s", lastError), lastError)
	}
	return pass("ok", fmt.Sprintf("The certificate for %s (DESKDB_TLS=%s) is valid until %s (%d days).", st.Host, mode, st.NotAfter.Format(time.DateOnly), days),
		string(mode), st.Host, st.NotAfter.Format(time.DateOnly), days)
}

func lastErrorText(e string) string {
	if e == "" {
		return ""
	}
	return "Last error: " + e + "."
}
