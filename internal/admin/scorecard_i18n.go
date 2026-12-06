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
	"secret_key": {"Wiederherstellungs-Kit gesichert",
		"Verschlüsselte Backups lassen sich nach einem Festplattenverlust nur mit dem geheimen Schlüssel und dem Wiederherstellungsschlüssel einspielen. Das Kit enthält beide: herunterladen, offline aufbewahren und bestätigen."},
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

	"backups/none":            plain("Geplante Backups sind ausgeschaltet."),
	"backups/none_yet":        format("Backups sind geplant (%v), aber noch keines ist gelaufen."),
	"backups/never_succeeded": plain("Backups sind geplant, aber keines war erfolgreich."),
	"backups/stale":           format("Das letzte erfolgreiche Backup war am %v, vor mehr als 2 Tagen."),
	"backups/ok":              format("Das letzte erfolgreiche Backup war am %v."),

	"secret_key/unconfirmed": plain("Das Wiederherstellungs-Kit wurde noch nicht heruntergeladen und bestätigt. Öffnen Sie dazu die Checkliste im Admin-Bereich."),
	"secret_key/ok":          format("Ein Admin hat am %v bestätigt, dass das Wiederherstellungs-Kit gesichert ist."),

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

// M5-S02: health checks of the database and its storage.

// num converts a finding's value to a float; anything else is zero.
func num(v any) float64 {
	switch n := v.(type) {
	case int64:
		return float64(n)
	case int:
		return float64(n)
	case float64:
		return n
	}
	return 0
}

func init() {
	scorecardDE["db_checksums"] = scorecardText{"Datenprüfsummen sind eingeschaltet",
		"Seitenprüfsummen sind der Weg, auf dem PostgreSQL erkennt, dass ein Datenträger oder Dateisystem Daten stillschweigend beschädigt hat. Ohne sie fällt Korruption erst auf, wenn eine Abfrage scheitert, oder nie."}
	scorecardDE["db_checksum_failures"] = scorecardText{"Keine Prüfsummenfehler",
		"Eine fehlgeschlagene Prüfsumme heißt: Eine von der Platte gelesene Seite ist nicht das, was PostgreSQL geschrieben hat. Der Speicher ist beschädigt."}
	scorecardDE["db_collation"] = scorecardText{"Versionen der Sortierregeln stimmen überein",
		"Ändert die C-Bibliothek oder ICU hinter einer Sortierung ihre Regeln, können mit den alten Regeln gebaute Indizes stillschweigend falsch sein, und eindeutige Schlüssel werden nicht mehr durchgesetzt."}
	scorecardDE["db_wraparound"] = scorecardText{"Alter der Transaktions-IDs ist unkritisch",
		"Läuft der Zähler der Transaktions-IDs oder Multixacts über, nimmt PostgreSQL zum Schutz der Daten keine Schreibzugriffe mehr an. Autovacuum hält das Alter niedrig; ein steigendes Alter heißt, dass es das nicht schafft."}
	scorecardDE["db_transactions"] = scorecardText{"Keine lange offenen oder vergessenen Transaktionen",
		"Eine offen gelassene oder nie abgeschlossene vorbereitete Transaktion hält Vacuum zurück, bläht Tabellen auf und führt schließlich zum Schreibstopp."}
	scorecardDE["db_replication_slots"] = scorecardText{"Keine inaktiven Replikationsslots",
		"Ein inaktiver Replikationsslot lässt PostgreSQL Write-Ahead-Log für einen Leser aufheben, den es nicht mehr gibt, bis der Datenträger voll ist."}
	scorecardDE["db_tls"] = scorecardText{"Datenbankverbindung wird überprüft",
		"Eine ungeprüfte Datenbankverbindung über ein Netzwerk kann von jedem auf dem Weg gelesen oder umgeleitet werden, samt Passwort und allen Daten."}
	scorecardDE["db_clock"] = scorecardText{"Uhren von Datenbank und App stimmen überein",
		"Ablaufzeiten, Ratenbegrenzungen, Zeitpläne und das Audit-Protokoll nutzen beide Uhren. Ein großer Unterschied lässt Sitzungen und Tokens zu früh oder zu spät ablaufen."}

	const docs = "Siehe docs/OPERATIONS.md, „Database health checks“."
	for k, f := range map[string]finding{
		"db_checksums/on": plain("Datenprüfsummen sind eingeschaltet."),
		"db_checksums/off": plain("Datenprüfsummen sind aus, daher bleibt stille Datenträgerkorruption unbemerkt. Schalten Sie sie offline ein: PostgreSQL stoppen, " +
			"als Benutzer postgres `pg_checksums --enable -D <Datenverzeichnis>` ausführen, PostgreSQL wieder starten (im laufenden Betrieb geht das nicht). " + docs),
		"db_checksums/changing": format("Datenprüfsummen werden gerade umgestellt (%v); prüfen Sie erneut, wenn das fertig ist."),

		"db_checksum_failures/unchecked": plain("Datenprüfsummen sind aus, daher kann PostgreSQL keine Fehler zählen; siehe die Prüfung darüber."),
		"db_checksum_failures/none":      plain("PostgreSQL hat in dieser Datenbank keinen Prüfsummenfehler gesehen."),
		"db_checksum_failures/failures": format("PostgreSQL hat in dieser Datenbank %v Prüfsummenfehler gesehen, zuletzt am %v. " +
			"Der Speicher ist beschädigt: Spielen Sie das letzte Backup auf gesunder Hardware ein und prüfen Sie den Datenträger."),

		"db_collation/no_version": plain("Der Anbieter der Sortierung meldet keine Version, daher gibt es nichts zu vergleichen."),
		"db_collation/ok":         format("Die gespeicherte Version von %v Sortierung(en) entspricht der verwendeten."),
		"db_collation/mismatch": format("Die Sortierregeln haben sich seit der Aufzeichnung geändert: %v. Indizes auf Textspalten können falsch sein. " +
			"Führen Sie REINDEX DATABASE aus, danach ALTER DATABASE ... REFRESH COLLATION VERSION (und ALTER COLLATION ... REFRESH VERSION). " + docs),

		"db_wraparound/ok": func(a []any) string { return wraparoundDE(a, "") },
		"db_wraparound/rising": func(a []any) string {
			return wraparoundDE(a, " Prüfen Sie auf lange offene Transaktionen und darauf, dass Autovacuum läuft.")
		},
		"db_wraparound/high": func(a []any) string {
			return wraparoundDE(a, " Vacuum kommt nicht hinterher: Finden Sie heraus, was es zurückhält (offene oder vorbereitete Transaktionen, Replikationsslots), und führen Sie VACUUM (FREEZE) auf den ältesten Tabellen aus.")
		},

		"db_transactions/ok": plain("Keine Transaktion ist länger als eine Stunde offen oder vorbereitet."),
		"db_transactions/prepared": format("%v vorbereitete Transaktion(en) sind älter als eine Stunde (die älteste %v). Niemand hat sie abgeschlossen, und sie halten Vacuum zurück. " +
			"Schließen Sie sie mit COMMIT PREPARED oder ROLLBACK PREPARED ab (siehe pg_prepared_xacts)."),
		"db_transactions/open": format("Eine Transaktion ist seit %v offen. Sie hält Vacuum zurück; finden Sie sie in pg_stat_activity und beenden Sie die Sitzung, wenn sie hängt."),

		"db_replication_slots/ok": plain("Kein Replikationsslot ist inaktiv."),
		"db_replication_slots/inactive": format("%v Replikationsslot(s) sind inaktiv (%v), daher hebt PostgreSQL Write-Ahead-Log für sie auf und der Datenträger füllt sich. " +
			"Bringen Sie den Leser zurück oder löschen Sie den Slot mit pg_drop_replication_slot()."),

		"db_tls/local":    plain("Die Datenbank liegt auf diesem Rechner (Socket oder Loopback), die Verbindung verlässt ihn nicht."),
		"db_tls/verified": plain("Die Datenbankverbindung prüft Serverzertifikat und Hostnamen (sslmode=verify-full)."),
		"db_tls/public": format("Die Datenbank auf %v wird über ein öffentliches Netz mit sslmode=%v erreicht, die Verbindung kann gelesen oder umgeleitet werden. " +
			"Setzen Sie sslmode=verify-full (und sslrootcert) in DESKDB_DATABASE_URL und schalten Sie TLS in PostgreSQL ein."),
		"db_tls/private": format("Die Datenbank auf %v wird über ein privates Netz mit sslmode=%v erreicht: andere Rechner in diesem Netz können die Verbindung lesen oder umleiten. " +
			"Setzen Sie sslmode=verify-full (und sslrootcert) in DESKDB_DATABASE_URL und schalten Sie TLS in PostgreSQL ein."),

		"db_clock/ok": func(a []any) string {
			return fmt.Sprintf("Die Uhren von Datenbank und App weichen um %s Sekunden voneinander ab.", decimal(num(a[0]), 1))
		},
		"db_clock/skew": func(a []any) string {
			dir := "vor"
			if behind, _ := a[1].(bool); behind {
				dir = "hinter"
			}
			return fmt.Sprintf("Die Uhr der Datenbank geht %s Sekunden %s der Uhr der App (mehr als 30). Gleichen Sie beide Rechner per NTP ab (chrony oder systemd-timesyncd).", decimal(num(a[0]), 0), dir)
		},
	} {
		scorecardFindingsDE[k] = f
	}
}

// wraparoundDE writes the age finding in German, with the hint appended.
func wraparoundDE(a []any, hint string) string {
	return fmt.Sprintf("Alter der Transaktions-ID %s Mrd., Alter der Multixacts %s Mrd. (der Stopp liegt bei etwa 2,1 Mrd.).%s",
		decimal(num(a[0])/1e9, 2), decimal(num(a[1])/1e9, 2), hint)
}

// M5-S04: encrypted backups, and not on the disk they protect.
func init() {
	scorecardDE["backup_encryption"] = scorecardText{"Backups sind verschlüsselt",
		"Ein unverschlüsseltes Archiv enthält jeden Datensatz und jeden Anhang. Wer eine Kopie bekommt, aus einem Cloud-Bucket, von einem verlorenen Datenträger oder aus einem vergessenen Download, kann alles lesen."}
	scorecardDE["backup_location"] = scorecardText{"Backups liegen nicht auf demselben Datenträger wie die Daten",
		"Ein Backup auf dem Datenträger, den es schützt, geht mit ihm verloren, und ein voller Datenträger stoppt beides. Legen Sie Archive auf einen anderen Datenträger oder in einen S3-kompatiblen Bucket."}
	scorecardFindingsDE["backup_encryption/none"] = plain("Backups werden unverschlüsselt geschrieben. Wer eine Kopie bekommt, kann alle Daten lesen. Wählen Sie im Bereich Backups den Wiederherstellungsschlüssel (Standard) oder eine Passphrase.")
	scorecardFindingsDE["backup_encryption/passphrase"] = plain("Backups sind mit einer Passphrase verschlüsselt.")
	scorecardFindingsDE["backup_encryption/instance_key"] = plain("Backups sind mit dem geheimen Schlüssel der Instanz verschlüsselt.")
	scorecardFindingsDE["backup_encryption/recovery_key"] = plain("Backups sind mit dem Wiederherstellungsschlüssel verschlüsselt.")
	scorecardFindingsDE["backup_location/remote"] = plain("Backups gehen in einen S3-kompatiblen Bucket, nicht auf einen Datenträger dieses Servers.")
	scorecardFindingsDE["backup_location/same_disk"] = func(a []any) string {
		name := fmt.Sprint(a[1])
		if name == "the PostgreSQL data directory" {
			name = "dem PostgreSQL-Datenverzeichnis"
		}
		return fmt.Sprintf("Backups werden nach %v geschrieben, das auf demselben Datenträger liegt wie %s (%v). "+
			"Ein Datenträgerausfall verliert Daten und Backups zugleich. Nutzen Sie einen anderen Datenträger (DESKDB_BACKUP_DIR) oder einen S3-kompatiblen Bucket.", a[0], name, a[2])
	}
	scorecardFindingsDE["backup_location/unknown"] = plain("Auf welchem Datenträger das Backup-Verzeichnis liegt, lässt sich auf diesem System nicht lesen.")
	scorecardFindingsDE["backup_location/ok"] = format("Das Backup-Verzeichnis %v liegt auf einem anderen Datenträger als die Daten.")
}

// M5-S09: the database role.
func init() {
	scorecardDE["db_role"] = scorecardText{"Die Datenbankrolle hat minimale Rechte",
		"Läuft der Server als PostgreSQL-Superuser, kann ein Fehler, der SQL erreicht, Dateien des Datenbankrechners lesen und dort Programme ausführen. Der Server sollte als Rolle verbinden, die nichts besitzt und die Tabellen von DeskDB nicht ändern kann."}
	scorecardFindingsDE["db_role/superuser"] = format("Der Server verbindet als %v, einen PostgreSQL-Superuser. Ein Fehler, der SQL erreicht, könnte Dateien lesen und Programme auf dem Datenbankrechner ausführen. " +
		"Führen Sie `deskdb migrate` mit dieser Verbindung aus, um die Rollen anzulegen, und setzen Sie dann DESKDB_DATABASE_URL auf deskdb_app (docs/INSTALL.md, „Database roles“).")
	scorecardFindingsDE["db_role/dangerous"] = format("Die Rolle %v des Servers hat %v; das gibt Zugriff auf den Datenbankrechner oder auf andere Rollen. " +
		"Nutzen Sie eine Rolle ohne diese Rechte (docs/INSTALL.md, „Database roles“).")
	scorecardFindingsDE["db_role/owner"] = format("Der Server verbindet als %v, das auch die Tabellen von DeskDB besitzt; ein Fehler, der SQL erreicht, könnte das Schema ändern. " +
		"Nutzen Sie die Einrichtung mit drei Rollen: deskdb_app für `deskdb serve` und deskdb_owner in DESKDB_OWNER_DATABASE_URL für migrate, backup und restore (docs/INSTALL.md, „Database roles“).")
	// M5 review S1
	scorecardFindingsDE["db_role/owner_url"] = format("DESKDB_OWNER_DATABASE_URL ist in der Umgebung des Servers gesetzt. Wer den Serverprozess übernimmt, könnte sie lesen und die Eigentümerrolle nutzen; deshalb startet `deskdb serve` damit nicht. " +
		"Geben Sie sie nur `deskdb maintain` (docs/UPGRADING.md, „The maintenance process“). Der Server verbindet als %v.")
	scorecardFindingsDE["db_role/maintain_missing"] = func(a []any) string {
		since := fmt.Sprint(a[0])
		if since == "it was set up (never seen)" {
			since = "der Einrichtung (noch nie gesehen)"
		}
		return "Seit " + since + " hat kein `deskdb maintain`-Prozess die Wartungsaufgaben ausgeführt: Die Wiederherstellungsprobe, die Aufbewahrung des Audit-Protokolls, der signierte Audit-Anker und der Neuaufbau nach einer Collation-Änderung warten darauf. " +
			"Starten Sie ihn mit DESKDB_OWNER_DATABASE_URL (docs/OPERATIONS.md, „The maintenance process“)."
	}
	scorecardFindingsDE["db_role/least_privilege"] = format("Der Server verbindet als %v; die Rolle kann die Tabellen von DeskDB nicht ändern, keine Rollen anlegen und den Datenbankrechner nicht erreichen.")
}

// M5-S07: the off-site copy.
func init() {
	scorecardDE["backup_offsite"] = scorecardText{"Off-Site-Kopie",
		"Backups auf demselben Server gehen mit ihm verloren: Brand, Diebstahl oder ein defekter Datenträger nehmen Daten und Backups zugleich. Eine Kopie in einem S3-kompatiblen Bucket, auf einem SFTP-Server oder in einem WebDAV-Ordner übersteht das."}
	scorecardFindingsDE["backup_offsite/none"] = plain("Backups liegen nur auf diesem Server. Fügen Sie im Bereich Backups ein Off-Site-Ziel (S3, SFTP oder WebDAV) hinzu, damit jedes Backup auch weggeschrieben wird.")
	scorecardFindingsDE["backup_offsite/never"] = plain("Ein Off-Site-Ziel ist eingerichtet, aber noch kein Backup wurde dorthin kopiert. Starten Sie ein Backup und sehen Sie sich seine Kopien im Bereich Backups an.")
	scorecardFindingsDE["backup_offsite/failing"] = format("Das letzte Backup konnte nicht off-site kopiert werden: %v")
	scorecardFindingsDE["backup_offsite/ok"] = format("Die letzte Off-Site-Kopie entstand am %[2]v (%[1]v).")
	scorecardFindingsDE["backup_offsite/ok_protected"] = format("Die letzte Off-Site-Kopie entstand am %[2]v (%[1]v). Der Bucket hat Versionierung oder Object Lock, gelöschte oder überschriebene Archive lassen sich wiederherstellen.")
	scorecardFindingsDE["backup_offsite/ok_unprotected"] = format("Die letzte Off-Site-Kopie entstand am %[2]v (%[1]v). Der Bucket behält keine alten Versionen und hat kein Object Lock: Wer seine Schlüssel hat, kann die Backups löschen. Schalten Sie Versionierung oder Object Lock ein.")
	scorecardFindingsDE["backup_location/same_disk_offsite"] = func(a []any) string {
		name := fmt.Sprint(a[1])
		if name == "the PostgreSQL data directory" {
			name = "dem PostgreSQL-Datenverzeichnis"
		}
		return fmt.Sprintf("Backups werden auch off-site kopiert; die lokale Kopie in %v liegt auf demselben Datenträger wie %s (%v), das ist vertretbar.", a[0], name, a[2])
	}
}

// M5-S06: the last verified restore.
func init() {
	scorecardDE["backup_verified"] = scorecardText{"Letzte geprüfte Wiederherstellung",
		"Ein Backup ist erst bewiesen, wenn es eingespielt wurde. DeskDB spielt jede Woche das neueste Backup in eine Probedatenbank ein, vergleicht die Zeilenzahlen und prüft die Kopie auf Beschädigungen."}
	skipped := func(prefix string) finding {
		return func(a []any) string {
			reason := fmt.Sprint(a[len(a)-1])
			return prefix + " Die letzte Probe lief nicht: " + reason
		}
	}
	scorecardFindingsDE["backup_verified/off"] = plain("Die wöchentliche Wiederherstellungsprobe ist ausgeschaltet (Einstellung verify.restore_drill).")
	scorecardFindingsDE["backup_verified/no_backup"] = plain("Es gibt noch kein Backup, das sich einspielen ließe.")
	scorecardFindingsDE["backup_verified/failed"] = format("Die letzte Wiederherstellungsprobe ist fehlgeschlagen: %v")
	scorecardFindingsDE["backup_verified/never"] = plain("Noch kein Backup wurde eingespielt und geprüft. Die erste Probe läuft innerhalb einer Woche nach dem ersten Backup.")
	scorecardFindingsDE["backup_verified/never_old"] = plain("Noch kein Backup wurde eingespielt und geprüft, obwohl das erste Backup über 30 Tage alt ist.")
	scorecardFindingsDE["backup_verified/never_skipped"] = skipped("Noch kein Backup wurde eingespielt und geprüft.")
	scorecardFindingsDE["backup_verified/never_old_skipped"] = skipped("Noch kein Backup wurde eingespielt und geprüft, obwohl das erste Backup über 30 Tage alt ist.")
	scorecardFindingsDE["backup_verified/stale"] = format("Die letzte geprüfte Wiederherstellung war am %v, vor mehr als 30 Tagen.")
	scorecardFindingsDE["backup_verified/stale_skipped"] = func(a []any) string {
		return fmt.Sprintf("Die letzte geprüfte Wiederherstellung war am %v, vor mehr als 30 Tagen. Die letzte Probe lief nicht: %v", a[0], a[1])
	}
	scorecardFindingsDE["backup_verified/old"] = format("Die letzte geprüfte Wiederherstellung war am %v, vor mehr als 14 Tagen.")
	scorecardFindingsDE["backup_verified/old_skipped"] = func(a []any) string {
		return fmt.Sprintf("Die letzte geprüfte Wiederherstellung war am %v, vor mehr als 14 Tagen. Die letzte Probe lief nicht: %v", a[0], a[1])
	}
	scorecardFindingsDE["backup_verified/ok"] = format("Das neueste Backup wurde am %[1]v (vor %[2]v Tagen) in eine Probedatenbank eingespielt und geprüft.")
	scorecardFindingsDE["backup_verified/ok_noamcheck"] = func(a []any) string {
		return fmt.Sprintf("Das neueste Backup wurde am %v (vor %v Tagen) in eine Probedatenbank eingespielt und geprüft. pg_amcheck lief nicht: %v", a[0], a[1], a[2])
	}
}

// M5-S16: the built-in HTTPS certificate.
func init() {
	scorecardDE["tls_certificate"] = scorecardText{"Zertifikat des eingebauten HTTPS ist gültig und wird erneuert",
		"Ist DESKDB_TLS an, liefert DeskDB selbst HTTPS aus. Ein Zertifikat, das ohne Erneuerung abläuft, sperrt jeden Browser aus."}
	de := func(a []any, i int) string {
		if len(a) > i {
			if s := fmt.Sprint(a[i]); s != "" && s != "<nil>" {
				return " Letzter Fehler: " + s + "."
			}
		}
		return ""
	}
	scorecardFindingsDE["tls_certificate/off"] = plain("Das eingebaute HTTPS ist aus (DESKDB_TLS=off): TLS endet an Ihrem Reverse-Proxy, siehe die ersten beiden Prüfungen.")
	scorecardFindingsDE["tls_certificate/offline"] = plain("Nur ein laufender Server kann das beurteilen; öffnen Sie die Einrichtungsprüfung im Adminbereich.")
	scorecardFindingsDE["tls_certificate/no_cert"] = func(a []any) string {
		return fmt.Sprintf("Noch kein Zertifikat für %v (DESKDB_TLS=%v).%s", a[1], a[0], de(a, 2))
	}
	scorecardFindingsDE["tls_certificate/expiring"] = func(a []any) string {
		return fmt.Sprintf("Das Zertifikat für %v läuft am %v ab (%v Tage) und wurde nicht erneuert.%s", a[1], a[2], a[3], de(a, 4))
	}
	scorecardFindingsDE["tls_certificate/reload_failed"] = format("Die Zertifikatsdateien haben sich geändert, sind aber unbrauchbar; das alte Zertifikat bleibt in Gebrauch: %v")
	scorecardFindingsDE["tls_certificate/ok"] = format("Das Zertifikat für %[2]v (DESKDB_TLS=%[1]v) ist gültig bis %[3]v (%[4]v Tage).")
}

// M5-S15: post-quantum status.
func init() {
	scorecardDE["post_quantum_transport"] = scorecardText{"Ausgehende Verbindungen nutzen einen hybriden Post-Quanten-Schlüsselaustausch",
		"Mitgeschnittener Datenverkehr lässt sich später mit einem Quantencomputer entschlüsseln, wenn der Schlüsselaustausch nicht hybrid ist (X25519MLKEM768). " +
			"DeskDB bietet ihn bei jeder ausgehenden Verbindung an; die Gegenseite entscheidet. Lokale Sockets brauchen keinen."}
	scorecardFindingsDE["post_quantum_transport/offline"] = plain("Nur ein laufender Server kann das beurteilen; öffnen Sie die Einrichtungsprüfung im Adminbereich.")
	scorecardFindingsDE["post_quantum_transport/none_seen"] = plain("Es wurde noch keine ausgehende Verbindung beobachtet. Der Schlüsselaustausch jeder Verbindung wird bei der ersten Nutzung festgehalten.")
	scorecardFindingsDE["post_quantum_transport/refused"] = format("Verbindungen wurden am letzten Tag abgelehnt, weil „Hybrid verlangen“ an ist und die Gegenseite keine Hybridgruppe anbietet: %v.")
	scorecardFindingsDE["post_quantum_transport/classical"] = format("%v Ziel(e) haben nur einen klassischen Schlüsselaustausch ausgehandelt: %v. Bitten Sie den Betreiber, X25519MLKEM768 zu aktivieren, oder nehmen Sie es in Kauf.")
	scorecardFindingsDE["post_quantum_transport/ok"] = format("Jedes beobachtete Ziel hat einen hybriden Schlüsselaustausch ausgehandelt (%v) oder ist lokal (%v).")
}

// M5-S12: point-in-time recovery.
func init() {
	scorecardDE["pitr"] = scorecardText{"Wiederherstellung auf einen Zeitpunkt",
		"Das tägliche Backup verliert die Arbeit des Tages, wenn abends ein Datenträger ausfällt. Mit WAL-Archivierung und einem wöchentlichen Basis-Backup lässt sich die Datenbank auf jeden Moment wiederherstellen, Minuten vor dem Verlust."}
	f := scorecardFindingsDE
	f["pitr/off"] = plain("PostgreSQL archiviert sein WAL nicht, eine Wiederherstellung reicht also nur bis zum letzten täglichen Backup. Die Compose- und All-in-one-Installationen archivieren selbst; für ein eigenes PostgreSQL siehe docs/PITR.md, für eine verwaltete Datenbank nutzen Sie die Zeitpunkt-Wiederherstellung des Anbieters.")
	f["pitr/external_failing"] = format("PostgreSQL archiviert sein WAL außerhalb von DeskDB, aber der letzte Versuch ist fehlgeschlagen (%v). Prüfen Sie den archive_command des Servers.")
	f["pitr/external_ok"] = format("PostgreSQL archiviert sein WAL außerhalb von DeskDB (archive_mode %v, %v Dateien archiviert). Wiederherstellungen auf einen Zeitpunkt laufen mit den Werkzeugen dieser Einrichtung.")
	f["pitr/archive_mode_off"] = format("DESKDB_PITR_SPOOL ist gesetzt, aber archive_mode von PostgreSQL ist %v: nichts kommt im Spool an. Starten Sie PostgreSQL mit den Archiv-Einstellungen aus deploy/compose.yml.")
	f["pitr/archive_failing"] = format("Der letzte Versuch von PostgreSQL, WAL zu archivieren, ist fehlgeschlagen (%v). Prüfen Sie das Protokoll von PostgreSQL und das Spool-Verzeichnis.")
	f["pitr/lag_high"] = func(a []any) string {
		s := fmt.Sprintf("Die älteste WAL-Datei wartet seit %v Minuten im Spool: Ein Datenträgerverlust jetzt verliert so viel.", a[0])
		if e := fmt.Sprint(a[1]); e != "" {
			s += " Die Übertragung schlägt fehl: " + e
		}
		return s
	}
	f["pitr/verify_failed"] = format("Das neueste Basis-Backup ließ sich nicht prüfen: %v")
	f["pitr/no_replication"] = format("WAL wird archiviert, aber kein Basis-Backup ist möglich: Die Replikationsverbindung (DESKDB_REPLICATION_DATABASE_URL) fehlt. Auf einer bestehenden Compose-Installation DESKDB_REPLICATION_PASSWORD in .env setzen, `docker compose -f deploy/compose.yml up -d` ausführen, dann einmal: %v (docs/UPGRADING.md).")
	f["pitr/no_base"] = plain("WAL wird archiviert; das erste Basis-Backup ist noch nicht fertig, daher lässt sich noch auf keinen Zeitpunkt wiederherstellen. Es startet von selbst innerhalb weniger Minuten.")
	f["pitr/base_stale"] = format("Das neueste geprüfte Basis-Backup ist vom %v, vor mehr als 14 Tagen.")
	f["pitr/base_old"] = format("Das neueste geprüfte Basis-Backup ist vom %v, vor mehr als 8 Tagen. Das wöchentliche ist nicht gelungen.")
	f["pitr/gap_open"] = format("Die WAL-Archivierung wurde angehalten, damit der Server weiterläuft (%[2]v): Änderungen seit %[1]v lassen sich bis zum nächsten Basis-Backup nicht auf einen Zeitpunkt wiederherstellen.")
	f["pitr/lag"] = format("Die älteste WAL-Datei wartet seit %v Minuten im Spool.")
	f["pitr/local_only"] = format("Wiederherstellungen reichen bis %v zurück, aber WAL und Basis-Backups bleiben auf diesem Server: Das schützt vor Fehlern, nicht vor dem Verlust dieses Datenträgers. Fügen Sie im Bereich Backups ein externes Ziel hinzu.")
	f["pitr/ok_plain"] = format("Wiederherstellungen erreichen jeden Moment seit %v (neuestes Basis-Backup %v). WAL und Basis-Backups sind wie die Backups unverschlüsselt.")
	f["pitr/offsite_incomplete"] = format("Kein externes Ziel (%v) hält ein geprüftes Basis-Backup mit allen WAL-Dateien danach. Nach dem Verlust dieses Servers lässt sich also kein jüngerer Zeitpunkt wiederherstellen. Ein Basis-Backup für das Ziel startet von selbst; bleibt diese Meldung, prüfen Sie das Ziel im Bereich Backups.")
	f["pitr/targets_unknown"] = format("Die Ziele der Wiederherstellung auf einen Zeitpunkt lassen sich nicht lesen: %v")
	f["pitr/ok"] = format("Wiederherstellungen erreichen jeden Moment seit %v (neuestes Basis-Backup %v); WAL wird verschlüsselt außer Haus übertragen.")
}

// M7 translations: one slot per item. Add an init function only under your own marker.

// M7-D01
func init() {
	scorecardDE["table_health"] = scorecardText{"Keine Tabelle braucht Aufmerksamkeit",
		"Eine Tabelle, die sehr groß geworden ist, voller toter Zeilen steckt oder den Datenträger füllt, macht jede Ansicht darauf langsam oder hält die Instanz an. Die Liste der Tabellengesundheit zeigt, welche Tabellen und warum."}
	f := scorecardFindingsDE
	f["table_health/no_sample"] = plain("Die tägliche Stichprobe der Tabellengesundheit ist noch nicht gelaufen. Sie läuft jede Nacht.")
	f["table_health/ok"] = format("Keine Tabelle braucht Aufmerksamkeit (%v Tabellen geprüft).")
	f["table_health/attention"] = func(a []any) string {
		if n, _ := a[0].(int); n == 1 {
			return "1 Tabelle braucht Aufmerksamkeit. Öffnen Sie die Liste der Tabellengesundheit im Adminbereich."
		}
		return fmt.Sprintf("%v Tabellen brauchen Aufmerksamkeit. Öffnen Sie die Liste der Tabellengesundheit im Adminbereich.", a[0])
	}
}

// M7-D06

// M6 translations: one slot per item. Add an init function (as the M5 ones above)
// only under your own marker.

// M6-A01

// M6-A03

// M6-A05
func init() {
	scorecardDE["ai_tls"] = scorecardText{"Der KI-Anbieter wird über TLS erreicht",
		"Prompts und der API-Schlüssel gehen zum KI-Anbieter. Ohne TLS kann jeder auf dem Weg sie lesen."}
	scorecardDE["ai_private_endpoint"] = scorecardText{"Der KI-Anbieter liegt im öffentlichen Internet",
		"Ein Modell in einem privaten Netz ist nur erreichbar, weil ein Admin diesen Host bestätigt hat. Diese Zeile ist eine Information, kein Fehler."}
	scorecardDE["ai_redaction"] = scorecardText{"Schwärzung ist für einen gehosteten KI-Anbieter eingeschaltet",
		"Mit Schwärzung werden E-Mail-Adressen, Telefonnummern, IBAN-ähnliche Zeichenfolgen und lange Ziffernfolgen ersetzt, bevor Text die Instanz verlässt. Ein gehosteter Anbieter sieht alles, was nicht geschwärzt wird."}
	scorecardFindingsDE["ai_tls/off"] = plain("Es ist kein KI-Anbieter eingerichtet.")
	scorecardFindingsDE["ai_tls/plain"] = format("Der KI-Anbieter %v wird über unverschlüsseltes http erreicht: Prompts und API-Schlüssel können unterwegs gelesen werden. Verwenden Sie eine https://-Adresse.")
	scorecardFindingsDE["ai_tls/ok"] = format("Der KI-Anbieter %v wird über TLS erreicht.")
	scorecardFindingsDE["ai_private_endpoint/off"] = plain("Es ist kein KI-Anbieter eingerichtet.")
	scorecardFindingsDE["ai_private_endpoint/confirmed"] = format("Ein Admin hat bestätigt, dass %v, ein Host in einem privaten Netz, aufgerufen werden darf. Prompts bleiben in diesem Netz.")
	scorecardFindingsDE["ai_private_endpoint/public"] = format("Der KI-Anbieter %v liegt nicht in einem privaten Netz.")
	scorecardFindingsDE["ai_redaction/off"] = plain("Es ist kein KI-Anbieter eingerichtet.")
	scorecardFindingsDE["ai_redaction/off_hosted"] = format("Die Schwärzung ist ausgeschaltet, obwohl mit %v ein gehosteter KI-Anbieter eingerichtet ist: E-Mail-Adressen, Telefonnummern und Kontonummern in Prompts werden unverändert gesendet. Schalten Sie die Schwärzung ein, außer Sie brauchen sie in den Antworten.")
	scorecardFindingsDE["ai_redaction/local"] = format("Der KI-Anbieter %v ist ein Modell in einem privaten Netz, das ein Admin bestätigt hat.")
	scorecardFindingsDE["ai_redaction/ok"] = format("Die Schwärzung ist für den KI-Anbieter %v eingeschaltet.")
}

// M6-A08

// M6-A09
func init() {
	scorecardDE["agents_https"] = scorecardText{"Der Endpunkt für KI-Agenten wird über HTTPS erreicht",
		"Ein KI-Client sendet seinen API-Token mit jeder Anfrage. Über unverschlüsseltes HTTP kann jeder auf dem Weg ihn lesen und als sein Besitzer handeln."}
	scorecardDE["agents_unused"] = scorecardText{"Der Endpunkt für KI-Agenten wird genutzt",
		"Ein Endpunkt, den niemand nutzt, ist Angriffsfläche ohne Nutzen. Schalten Sie ihn aus, bis Sie ihn brauchen."}
	scorecardDE["agents_manage"] = scorecardText{"Kein Token mit „Verwalten“ wird über den Endpunkt für KI-Agenten genutzt",
		"„Verwalten“ (Mitglieder, Freigaben, Webhooks, Automatisierungen) ist für Skripte über REST gedacht und wird über /mcp ignoriert. Ein Token, das es hat und trotzdem einen Agenten anbindet, kann mehr als der Agent braucht."}
	scorecardDE["agents_idle_power"] = scorecardText{"Tokens, die Tabellen ändern oder löschen, werden genutzt",
		"Ein Token, das Tabellen und Felder ändern oder löschen darf und 30 Tage nicht genutzt wurde, ist Macht, die niemand braucht. Widerrufen Sie es und legen Sie bei Bedarf ein neues an."}
	scorecardFindingsDE["agents_https/off"] = plain("KI-Agenten können sich nicht verbinden: Der Schalter ist aus.")
	scorecardFindingsDE["agents_https/https"] = format("Die öffentliche Adresse %v nutzt HTTPS, die Tokens von KI-Agenten gehen also nicht im Klartext über die Leitung.")
	scorecardFindingsDE["agents_https/http"] = format("KI-Agenten können sich verbinden, obwohl die öffentliche Adresse %v kein HTTPS nutzt: Ihre API-Tokens gehen im Klartext über die Leitung. Setzen Sie eine https://-Adresse oder schalten Sie den Schalter aus.")
	scorecardFindingsDE["agents_unused/off"] = plain("KI-Agenten können sich nicht verbinden: Der Schalter ist aus.")
	scorecardFindingsDE["agents_unused/used"] = plain("Ein KI-Agent hat den Endpunkt in den letzten 90 Tagen genutzt.")
	scorecardFindingsDE["agents_unused/unknown"] = plain("Wann der Schalter eingeschaltet wurde, ist nicht bekannt, deshalb lässt sich nicht sagen, wie lange der Endpunkt ungenutzt blieb.")
	scorecardFindingsDE["agents_unused/recent"] = plain("Der Endpunkt wurde vor weniger als 90 Tagen eingeschaltet.")
	scorecardFindingsDE["agents_unused/unused"] = plain("Der Endpunkt für KI-Agenten ist an und seit 90 Tagen hat ihn kein Agent genutzt. Schalten Sie ihn aus, bis Sie ihn brauchen.")
	scorecardFindingsDE["agents_manage/none"] = plain("Kein Token mit „Verwalten“ wurde über den Endpunkt für KI-Agenten genutzt.")
	scorecardFindingsDE["agents_manage/manage"] = format("%v Token mit „Verwalten“ wurden zuletzt über den Endpunkt für KI-Agenten genutzt. „Verwalten“ wird dort ignoriert, aber ein Agent sollte einen Token bekommen, der im Dialog „KI-Agent verbinden“ für ihn angelegt wurde.")
	scorecardFindingsDE["agents_idle_power/none"] = plain("Jeder Token, der Tabellen ändern oder löschen darf, wurde in den letzten 30 Tagen genutzt.")
	scorecardFindingsDE["agents_idle_power/idle"] = format("%v Token, die Tabellen ändern oder löschen dürfen, wurden 30 Tage nicht genutzt. Widerrufen Sie sie.")
}

// M6-A13

// M6-A15
func init() {
	scorecardDE["sql_role"] = scorecardText{"Die SQL-Rolle kann nur die SQL-Sichten lesen",
		"Agenten führen ihr SQL als Rolle deskdb_sql aus. Kann sie mehr als die Sichten der für SQL geöffneten Basen lesen (ein zusätzliches Recht, eine Mitgliedschaft, eine Einstellung), kann ein Agent das auch. Solange die Prüfung fehlschlägt, ist SQL auf der ganzen Instanz nicht verfügbar."}
	scorecardDE["sql_unused"] = scorecardText{"Für SQL geöffnete Basen werden mit SQL gelesen",
		"Eine Basis, die für SQL geöffnet ist und die seit 90 Tagen kein Agent mit SQL gelesen hat, ist Angriffsfläche ohne Nutzen. Schließen Sie sie in den Einstellungen der Basis, bis ein Agent sie braucht."}
	scorecardFindingsDE["sql_role/off"] = plain("SQL für Agenten ist nicht eingerichtet: DESKDB_SQL_DATABASE_URL ist nicht gesetzt.")
	scorecardFindingsDE["sql_role/ok"] = plain("Die Rolle deskdb_sql kann die SQL-Sichten lesen und sonst nichts.")
	scorecardFindingsDE["sql_role/failed"] = format("Die Selbstprüfung der Rolle deskdb_sql ist fehlgeschlagen (%v: %v), deshalb ist SQL auf dieser Instanz nicht verfügbar. Befunde insgesamt: %v.")
	scorecardFindingsDE["sql_unused/off"] = plain("SQL für Agenten ist nicht eingerichtet: DESKDB_SQL_DATABASE_URL ist nicht gesetzt.")
	scorecardFindingsDE["sql_unused/unused"] = format("%v Basen sind für SQL geöffnet und seit 90 Tagen hat sie kein Agent mit SQL gelesen. Schließen Sie sie in den Einstellungen der Basis, bis ein Agent sie braucht.")
	scorecardFindingsDE["sql_unused/used"] = plain("Jede für SQL geöffnete Basis wurde in den letzten 90 Tagen mit SQL gelesen oder vor weniger als 90 Tagen geöffnet.")
}

// M6-A19
