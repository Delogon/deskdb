package admin

import (
	"fmt"
	"strings"
)

// The scorecard's sentences are written in English where the checks are, and
// translated here by the check id and the finding's code. A check that has no
// entry (one a module added) keeps its English text. German is the one
// translation; adding another language is one more table, see docs/TRANSLATING.md.

type scorecardText struct{ Title, Why string }

type finding func(args []any) string

// plain is a finding without numbers.
func plain(s string) finding { return func([]any) string { return s } }

// format is a finding whose values come from Result.Args.
func format(layout string) finding {
	return func(args []any) string { return fmt.Sprintf(layout, args...) }
}

var scorecardDE = map[string]scorecardText{
	"public_origin": {"Öffentliche Adresse nutzt HTTPS",
		"Ohne HTTPS laufen Passwörter und Sitzungen im Klartext, und Browser verweigern sichere Cookies und HSTS."},
	"https_requests": {"Anfragen kommen wirklich per HTTPS an",
		"Wird dem Proxy vor DeskDB nicht vertraut, sieht der Server nur HTTP: falsche Client-Adressen im Protokoll und bei Ratenbegrenzungen."},
	"backups": {"Backups sind geplant und aktuell",
		"Ein fehlendes oder veraltetes Backup ist der einzige Schutz gegen Datenverlust."},
	"backup_tools": {"Backup-Werkzeuge",
		"Backups und Snapshots nutzen pg_dump und pg_restore. Fehlen sie oder sind sie älter als die Datenbank, lässt sich kein Backup erstellen oder einspielen."},
	"secret_key": {"Geheimer Schlüssel ist gesetzt und gesichert",
		"Der geheime Schlüssel verschlüsselt gespeicherte Passwörter und Backup-Zugangsdaten. Geht er verloren, sind sie nicht mehr lesbar."},
	"email": {"E-Mail funktioniert",
		"Einladungen, Passwort-Rücksetzungen und Warnungen brauchen E-Mail. Ein erfolgreicher Test ist der einzige Beweis."},
	"registration": {"Registrierung ist nicht für jeden offen",
		"Jeder im Internet könnte ein Konto anlegen, wenn die Registrierung ohne Domain-Liste offen ist."},
	"admins": {"Mindestens zwei Admins oder ein Wiederherstellungsweg",
		"Verliert der einzige Admin Passwort oder Gerät, kann niemand die Instanz verwalten."},
	"admin_2fa": {"Admins haben einen zweiten Faktor",
		"Ein Admin-Konto ohne zweiten Faktor ist das wertvollste Angriffsziel der Instanz."},
	"postgres": {"PostgreSQL ist unterstützt und passend dimensioniert",
		"Eine nicht unterstützte Version ist ungetestet, und zu wenige Verbindungen lassen den Server unter Last scheitern."},
	"dead_jobs": {"Keine toten Aufgaben älter als ein Tag",
		"Eine tote Aufgabe hat endgültig aufgegeben: eine E-Mail, ein Webhook oder ein Backup, das nie stattfand."},
	"disk": {"Speicherplatz für Daten und Backups",
		"Ein voller Datenträger stoppt Datenbank, Anhänge und Backups."},
	"updates": {"Server ist das neueste Release",
		"Releases enthalten Sicherheitskorrekturen. Die Update-Prüfung ist aus, solange Sie sie nicht einschalten, denn DeskDB sendet keine Telemetrie."},
}

var scorecardFindingsDE = map[string]finding{
	"*/error": format("Die Prüfung konnte nicht ausgeführt werden: %v"),

	"public_origin/no_origin":  plain("Die öffentliche Adresse ist nicht gesetzt."),
	"public_origin/https":      format("%v nutzt HTTPS, daher sind Cookies „Secure“ und HSTS wird gesendet."),
	"public_origin/local_http": format("%v ist unverschlüsseltes HTTP auf diesem Rechner, zum Ausprobieren in Ordnung, aber nicht für den Betrieb."),
	"public_origin/http":       format("%v ist unverschlüsseltes HTTP: keine sicheren Cookies und kein HSTS."),

	"https_requests/offline":   plain("Nur ein laufender Server kann das beurteilen; öffnen Sie die Einrichtungsprüfung im Adminbereich."),
	"https_requests/not_https": plain("Die öffentliche Adresse ist nicht HTTPS, siehe die erste Prüfung."),
	"https_requests/https":     format("Seit dem Serverstart kamen %v Anfragen per HTTPS an."),
	"https_requests/plain": func(a []any) string {
		hint := "Setzen Sie DESKDB_TRUSTED_PROXIES auf die Adresse Ihres Reverse-Proxys, damit dessen X-Forwarded-Proto beachtet wird."
		if trusted, _ := a[1].(bool); trusted {
			hint = "Ein vertrauenswürdiger Proxy ist eingerichtet, stellen Sie sicher, dass er X-Forwarded-Proto: https sendet."
		}
		return fmt.Sprintf("Alle %v Anfragen seit dem Serverstart kamen als unverschlüsseltes HTTP an. %s", a[0], hint)
	},
	"https_requests/no_data": plain("Es wurde noch keine Anfrage gesehen."),

	"backups/none":            plain("Es ist kein Backup-Zeitplan gesetzt."),
	"backups/none_yet":        format("Backups sind geplant (%v), aber noch keines ist gelaufen."),
	"backups/never_succeeded": plain("Backups sind geplant, aber keines war erfolgreich."),
	"backups/stale":           format("Das letzte erfolgreiche Backup war am %v, vor mehr als 2 Tagen."),
	"backups/ok":              format("Das letzte erfolgreiche Backup war am %v."),

	"secret_key/unset":       plain("Es ist kein geheimer Schlüssel gesetzt, daher können Passwörter und Zugangsdaten nicht verschlüsselt gespeichert werden."),
	"secret_key/unconfirmed": plain("Ein geheimer Schlüssel ist gesetzt, aber niemand hat bestätigt, dass er außerhalb des Servers gesichert ist."),
	"secret_key/ok":          plain("Ein geheimer Schlüssel ist gesetzt und ein Admin hat bestätigt, dass er gesichert ist."),

	"email/unset":                 plain("Es ist kein SMTP-Server eingerichtet."),
	"email/untested":              format("Der SMTP-Server %v ist eingerichtet, aber es wurde noch keine Testnachricht gesendet."),
	"email/failed":                format("Die letzte Testnachricht über %v ist fehlgeschlagen: %v"),
	"email/changed":               plain("Der SMTP-Server hat sich seit dem letzten erfolgreichen Test geändert, senden Sie einen neuen."),
	"email/ok":                    format("Eine Testnachricht über %v war am %v erfolgreich."),
	"registration/open":           plain("Jeder kann ein Konto anlegen. Beschränken Sie die Registrierung auf Einladungen oder eine Liste von E-Mail-Domains."),
	"registration/open_unlimited": plain("Jeder kann ein Konto anlegen und beliebig viele Arbeitsbereiche mit den Standardlimits erstellen. Beschränken Sie die Registrierung auf Einladungen oder E-Mail-Domains, oder setzen Sie quota.workspaces_per_user."),
	"registration/no_domains":     plain("Die Registrierung ist auf eine Domain-Liste beschränkt, aber die Liste ist leer."),
	"registration/domains":        format("Die Registrierung ist auf %v beschränkt."),
	"registration/closed":         plain("Konten werden nur per Einladung angelegt."),

	"admins/two":      format("%v Admins können sich anmelden."),
	"admins/recovery": plain("Ein Admin, und das Zurücksetzen des Passworts per E-Mail funktioniert als Wiederherstellungsweg."),
	"admins/one":      format("Nur %v Admin und keine getestete E-Mail für ein Zurücksetzen des Passworts. Machen Sie eine zweite Person zum Admin."),

	"admin_2fa/ok":      plain("Jeder Admin hat einen zweiten Faktor."),
	"admin_2fa/missing": format("%v von %v Admins haben weder eine Authentifizierungs-App noch einen Passkey."),

	"backup_tools/missing": plain("pg_dump oder pg_restore wurde nicht gefunden. Installieren Sie den PostgreSQL-Client (postgresql-client-19) oder setzen Sie DESKDB_PG_DUMP und DESKDB_PG_RESTORE (siehe INSTALL.md)."),
	"backup_tools/too_old": format("pg_dump ist Version %v, der PostgreSQL-Server aber Version %v. Installieren Sie einen mindestens ebenso neuen Client oder verweisen Sie DESKDB_PG_DUMP und DESKDB_PG_RESTORE darauf."),
	"backup_tools/error":   format("Die Backup-Werkzeuge lassen sich nicht ausführen: %v"),
	"backup_tools/ok":      format("pg_dump %v passt zu PostgreSQL %v."),

	"postgres/version": format("PostgreSQL %v ist älter als die unterstützte Version %v."),
	"postgres/connections": format("max_connections ist %v (%v reserviert), weniger als der Pool von %v plus %v Reserve für das Profil %v. " +
		"Führen Sie `deskdb config --postgres` aus, um Einstellungen vorgeschlagen zu bekommen."),
	"postgres/ok": format("PostgreSQL %v, max_connections %v."),

	"dead_jobs/dead": format("%v Aufgaben sind seit mehr als einem Tag tot."),
	"dead_jobs/ok":   plain("Keine Aufgabe ist seit mehr als einem Tag tot."),

	"disk/low": func(a []any) string {
		var parts []string
		for _, d := range disks(a) {
			parts = append(parts, fmt.Sprintf("%s (%s) hat %s%% frei", diskNameDE(d.Name), d.Path, decimal(d.Free*100, 1)))
		}
		return strings.Join(parts, "; ") + ", unter 10 %."
	},
	"disk/unknown": plain("Der freie Speicherplatz kann auf diesem System nicht gelesen werden."),
	"disk/ok": func(a []any) string {
		var parts []string
		for _, d := range disks(a) {
			parts = append(parts, fmt.Sprintf("%s %s %% frei", diskNameDE(d.Name), decimal(d.Free*100, 0)))
		}
		return strings.Join(parts, ", ") + "."
	},

	"updates/off":      plain("Die Update-Prüfung ist nicht eingeschaltet, daher kontaktiert DeskDB GitHub nicht. Schalten Sie sie ein, um von neuen Releases zu erfahren."),
	"updates/pending":  plain("Die Update-Prüfung ist eingeschaltet; die erste Prüfung ist noch nicht gelaufen."),
	"updates/error":    format("Die letzte Update-Prüfung ist fehlgeschlagen: %v"),
	"updates/dev":      format("Dies ist ein Entwicklungs-Build (%v); das neueste Release ist %v."),
	"updates/outdated": format("Release %v ist verfügbar; dieser Server läuft mit %v."),
	"updates/ok":       format("Dieser Server läuft mit %v, dem neuesten Release."),
}

func disks(args []any) []diskShare {
	if len(args) == 0 {
		return nil
	}
	d, _ := args[0].([]diskShare)
	return d
}

func diskNameDE(name string) string {
	if name == "data" {
		return "Daten"
	}
	return "Backups"
}

// decimal formats a number with a German decimal comma.
func decimal(v float64, places int) string {
	return strings.Replace(fmt.Sprintf("%.*f", places, v), ".", ",", 1)
}

// LocalizeRows returns the rows written in the language the request asked for
// (an Accept-Language value or a language tag). Anything without a
// translation stays English.
func LocalizeRows(rows []ScorecardRow, acceptLanguage string) []ScorecardRow {
	if !wantsGerman(acceptLanguage) {
		return rows
	}
	out := make([]ScorecardRow, len(rows))
	for i, r := range rows {
		if text, ok := scorecardDE[r.ID]; ok {
			r.Title, r.Why = text.Title, text.Why
		}
		f, ok := scorecardFindingsDE[r.ID+"/"+r.Code]
		if !ok && r.Code == "error" {
			f, ok = scorecardFindingsDE["*/error"]
		}
		if ok {
			r.Detail = safeFinding(f, r.args, r.Detail)
		}
		out[i] = r
	}
	return out
}

// safeFinding keeps the English sentence if a translation does not fit the
// values (a check changed its arguments without the table following).
func safeFinding(f finding, args []any, english string) (out string) {
	defer func() {
		if recover() != nil || strings.Contains(out, "%!") {
			out = english
		}
	}()
	return f(args)
}

// wantsGerman reports whether an Accept-Language header prefers German over
// English. The first listed language that is English or German wins.
func wantsGerman(header string) bool {
	for _, part := range strings.Split(header, ",") {
		tag, _, _ := strings.Cut(strings.TrimSpace(part), ";")
		base, _, _ := strings.Cut(strings.ToLower(tag), "-")
		switch base {
		case "de":
			return true
		case "en":
			return false
		}
	}
	return false
}

// M5-S01: filesystem check.
func init() {
	scorecardDE["filesystem"] = scorecardText{"Daten liegen auf einem lokalen Dateisystem",
		"NFS-, CIFS/SMB-, FUSE- und 9p-Einhängungen bieten PostgreSQL nicht die Sperr- und fsync-Garantien, auf die es sich verlässt, und eine hängende Einhängung friert die Datenbank ein. Nutzen Sie für die Daten einen lokalen Datenträger."}
	scorecardFindingsDE["filesystem/network"] = format("%v liegt auf einem Netzwerk- oder Userspace-Dateisystem. PostgreSQL braucht zuverlässiges Sperren und fsync; verschieben Sie die Daten auf einen lokalen Datenträger.")
	scorecardFindingsDE["filesystem/ok"] = plain("Die Datenverzeichnisse liegen auf lokalen Dateisystemen.")
	scorecardFindingsDE["filesystem/unsupported"] = plain("Der Dateisystemtyp lässt sich nur unter Linux lesen.")
}
