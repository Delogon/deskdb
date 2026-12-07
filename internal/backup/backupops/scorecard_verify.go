package backupops

// M5-S06: a backup that has never been restored is a hope, not a backup. The
// weekly restore drill (verify_run.go) restores the newest
// archive into a scratch database and checks it; this row says when that last
// worked.

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/scorecard"
)

// Thresholds of the "Last verified restore" row.
const (
	verifyWarnAfter = 14 * 24 * time.Hour
	verifyFailAfter = 30 * 24 * time.Hour
)

// VerifyChecks is the row "backup_verified".
func VerifyChecks() []scorecard.Check {
	return []scorecard.Check{{
		ID: "backup_verified", Title: "Last verified restore",
		Why: "A backup is proven only by restoring it. Every week DeskDB restores the newest backup into a scratch database, compares the row counts and checks the copy for corruption.",
		Fix: scorecard.ScorecardFix{Section: "backups"}, Run: checkVerifiedRestore,

		TitleDE: "Letzte geprüfte Wiederherstellung",
		WhyDE:   "Ein Backup ist erst bewiesen, wenn es eingespielt wurde. DeskDB spielt jede Woche das neueste Backup in eine Probedatenbank ein, vergleicht die Zeilenzahlen und prüft die Kopie auf Beschädigungen.",
		FindingsDE: map[string]scorecard.Finding{
			"off":               scorecard.Plain("Die wöchentliche Wiederherstellungsprobe ist ausgeschaltet (Einstellung verify.restore_drill)."),
			"no_backup":         scorecard.Plain("Es gibt noch kein Backup, das sich einspielen ließe."),
			"failed":            scorecard.Format("Die letzte Wiederherstellungsprobe ist fehlgeschlagen: %v"),
			"never":             scorecard.Plain("Noch kein Backup wurde eingespielt und geprüft. Die erste Probe läuft innerhalb einer Woche nach dem ersten Backup."),
			"never_old":         scorecard.Plain("Noch kein Backup wurde eingespielt und geprüft, obwohl das erste Backup über 30 Tage alt ist."),
			"never_skipped":     drillSkippedDE("Noch kein Backup wurde eingespielt und geprüft."),
			"never_old_skipped": drillSkippedDE("Noch kein Backup wurde eingespielt und geprüft, obwohl das erste Backup über 30 Tage alt ist."),
			"stale":             scorecard.Format("Die letzte geprüfte Wiederherstellung war am %v, vor mehr als 30 Tagen."),
			"stale_skipped": func(a []any) string {
				return fmt.Sprintf("Die letzte geprüfte Wiederherstellung war am %v, vor mehr als 30 Tagen. Die letzte Probe lief nicht: %v", a[0], a[1])
			},
			"old": scorecard.Format("Die letzte geprüfte Wiederherstellung war am %v, vor mehr als 14 Tagen."),
			"old_skipped": func(a []any) string {
				return fmt.Sprintf("Die letzte geprüfte Wiederherstellung war am %v, vor mehr als 14 Tagen. Die letzte Probe lief nicht: %v", a[0], a[1])
			},
			"ok": scorecard.Format("Das neueste Backup wurde am %[1]v (vor %[2]v Tagen) in eine Probedatenbank eingespielt und geprüft."),
			"ok_noamcheck": func(a []any) string {
				return fmt.Sprintf("Das neueste Backup wurde am %v (vor %v Tagen) in eine Probedatenbank eingespielt und geprüft. pg_amcheck lief nicht: %v", a[0], a[1], a[2])
			},
		},
	}}
}

func checkVerifiedRestore(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	st, err := ReadDrillState(ctx, env.Pool, env.Settings)
	if err != nil {
		return scorecard.Result{}, err
	}
	now := env.At()
	if !st.Enabled {
		return scorecard.Found(scorecard.StatusSkipped, "off", "Weekly restore drills are switched off (setting verify.restore_drill).")
	}
	failedSince := st.Latest != nil && st.Latest.Status == DrillFailed &&
		(st.LastVerified == nil || st.Latest.FinishedAt.After(*st.LastVerified))
	if failedSince {
		return scorecard.Found(scorecard.StatusFailing, "failed", "The latest restore drill failed: "+st.Latest.Error, st.Latest.Error)
	}
	reason := ""
	if st.Latest != nil && st.Latest.Status == DrillSkipped {
		reason = st.Latest.Reason
	}
	if st.LastVerified == nil {
		if st.FirstBackup == nil {
			return scorecard.Found(scorecard.StatusSkipped, "no_backup", "There is no backup to restore yet.")
		}
		age := now.Sub(*st.FirstBackup)
		status, code := scorecard.StatusWarning, "never"
		if age > verifyFailAfter {
			status, code = scorecard.StatusFailing, "never_old"
		}
		detail := "No backup has been restored and verified yet. The first drill runs within a week of the first backup."
		if reason != "" {
			code += "_skipped"
			detail = "No backup has been restored and verified yet. The last drill did not run: " + reason
		}
		return scorecard.Found(status, code, detail, reason)
	}
	when := st.LastVerified.UTC().Format("2006-01-02 15:04 UTC")
	age := now.Sub(*st.LastVerified)
	days := int(age.Hours() / 24)
	note := ""
	suffix := ""
	if st.AmcheckStatus == backup.AmcheckSkipped {
		note = " pg_amcheck did not run: " + st.AmcheckDetail
		suffix = "_noamcheck"
	}
	switch {
	case age > verifyFailAfter:
		code := "stale"
		detail := "The last verified restore was on " + when + ", more than 30 days ago."
		if reason != "" {
			code, detail = "stale_skipped", detail+" The last drill did not run: "+reason
		}
		return scorecard.Found(scorecard.StatusFailing, code, detail, when, reason)
	case age > verifyWarnAfter:
		code := "old"
		detail := "The last verified restore was on " + when + ", more than 14 days ago."
		if reason != "" {
			code, detail = "old_skipped", detail+" The last drill did not run: "+reason
		}
		return scorecard.Found(scorecard.StatusWarning, code, detail, when, reason)
	}
	return scorecard.Pass("ok"+suffix, "The newest backup was restored into a scratch database and verified on "+when+" ("+strconv.Itoa(days)+" days ago)."+note, when, days, st.AmcheckDetail)
}

// drillSkippedDE is a German finding that ends with the reason the last
// drill did not run, the finding's last value.
func drillSkippedDE(prefix string) scorecard.Finding {
	return func(a []any) string {
		reason := fmt.Sprint(a[len(a)-1])
		return prefix + " Die letzte Probe lief nicht: " + reason
	}
}
