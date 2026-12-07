package admin

import (
	"context"
	"fmt"
	"time"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/tlsserve"
)

// TLSChecks is the row "tls_certificate".
func TLSChecks() []scorecard.Check {
	return []scorecard.Check{{
		ID: "tls_certificate", Title: "Built-in HTTPS certificate is valid and renewing",
		Why: "With DESKDB_TLS on, DeskDB itself serves HTTPS. A certificate that expires without renewal locks every browser out.",
		Fix: scorecard.ScorecardFix{Setting: "DESKDB_TLS"}, Run: checkTLSCertificate,

		TitleDE: "Zertifikat des eingebauten HTTPS ist gültig und wird erneuert",
		WhyDE:   "Ist DESKDB_TLS an, liefert DeskDB selbst HTTPS aus. Ein Zertifikat, das ohne Erneuerung abläuft, sperrt jeden Browser aus.",
		FindingsDE: map[string]scorecard.Finding{
			"off":     scorecard.Plain("Das eingebaute HTTPS ist aus (DESKDB_TLS=off): TLS endet an Ihrem Reverse-Proxy, siehe die ersten beiden Prüfungen."),
			"offline": scorecard.Plain("Nur ein laufender Server kann das beurteilen; öffnen Sie die Einrichtungsprüfung im Adminbereich."),
			"no_cert": func(a []any) string {
				return fmt.Sprintf("Noch kein Zertifikat für %v (DESKDB_TLS=%v).%s", a[1], a[0], lastErrorDE(a, 2))
			},
			"expiring": func(a []any) string {
				return fmt.Sprintf("Das Zertifikat für %v läuft am %v ab (%v Tage) und wurde nicht erneuert.%s", a[1], a[2], a[3], lastErrorDE(a, 4))
			},
			"reload_failed": scorecard.Format("Die Zertifikatsdateien haben sich geändert, sind aber unbrauchbar; das alte Zertifikat bleibt in Gebrauch: %v"),
			"ok":            scorecard.Format("Das Zertifikat für %[2]v (DESKDB_TLS=%[1]v) ist gültig bis %[3]v (%[4]v Tage)."),
		},
	}}
}

func checkTLSCertificate(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	mode := env.Cfg.TLS.Mode
	if !env.Cfg.TLS.Enabled() {
		return scorecard.Found(scorecard.StatusSkipped, "off", "Built-in HTTPS is off (DESKDB_TLS=off): TLS ends at your reverse proxy, see the first two checks.")
	}
	srv := tlsserve.Current()
	if srv == nil {
		return scorecard.Found(scorecard.StatusSkipped, "offline", "Only a running server can tell; open the setup scorecard in the admin panel.")
	}
	st := srv.Status(ctx)
	lastError := st.LastError
	if !st.HasCert {
		return scorecard.Found(scorecard.StatusFailing, "no_cert", fmt.Sprintf("No certificate for %s yet (DESKDB_TLS=%s). %s", st.Host, mode, lastErrorText(lastError)), string(mode), st.Host, lastError)
	}
	days := int(st.NotAfter.Sub(env.At()).Hours() / 24)
	if st.NotAfter.Sub(env.At()) <= tlsserve.AlertWithin {
		return scorecard.Found(scorecard.StatusFailing, "expiring", fmt.Sprintf("The certificate for %s expires on %s (%d days) and has not been renewed. %s",
			st.Host, st.NotAfter.Format(time.DateOnly), days, lastErrorText(lastError)), string(mode), st.Host, st.NotAfter.Format(time.DateOnly), days, lastError)
	}
	if mode == kernel.TLSFile && lastError != "" {
		return scorecard.Found(scorecard.StatusWarning, "reload_failed", fmt.Sprintf("The certificate files changed but cannot be used, the old certificate stays in use: %s", lastError), lastError)
	}
	return scorecard.Pass("ok", fmt.Sprintf("The certificate for %s (DESKDB_TLS=%s) is valid until %s (%d days).", st.Host, mode, st.NotAfter.Format(time.DateOnly), days),
		string(mode), st.Host, st.NotAfter.Format(time.DateOnly), days)
}

func lastErrorText(e string) string {
	if e == "" {
		return ""
	}
	return "Last error: " + e + "."
}

// lastErrorDE is the German sentence about the renewal error in a[i], or "".
func lastErrorDE(a []any, i int) string {
	if len(a) > i {
		if s := fmt.Sprint(a[i]); s != "" && s != "<nil>" {
			return " Letzter Fehler: " + s + "."
		}
	}
	return ""
}
