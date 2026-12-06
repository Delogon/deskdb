package pitr

import "github.com/Delogon/deskdb/internal/alerts"

// Alerts of point-in-time recovery (docs/OPERATIONS.md).
const (
	// KeyChainBroken: WAL was dropped on purpose (or the spool was full), and
	// a window of time cannot be restored to a point in time.
	KeyChainBroken = "pitr.chain_broken"
	// KeyArchiveFailing: WAL is not reaching the targets.
	KeyArchiveFailing = "pitr.archive_failing"
	// KeyBaseBackupFailed: a base backup or its verification failed.
	KeyBaseBackupFailed = "pitr.base_backup_failed"
	// KeyEnabled is the notice sent once when archiving starts.
	KeyEnabled = "pitr.enabled"
)

func init() {
	alerts.Define(alerts.Def{
		Key: KeyChainBroken, Path: "/admin/backups",
		EN: alerts.Text{
			Title: "Point-in-time recovery has a gap",
			Body: "To keep the server running, WAL archiving was paused ({reason}) and {count} WAL file(s) were not kept, from {first} to {last}.\n" +
				"Changes between {from} and {until} cannot be restored to a point in time. Restores before {from} (from the older backup) and after {until} work. " +
				"The daily backups are not affected.",
		},
		DE: alerts.Text{
			Title: "Die Wiederherstellung auf einen Zeitpunkt hat eine Lücke",
			Body: "Damit der Server weiterläuft, wurde die WAL-Archivierung angehalten ({reason}) und {count} WAL-Datei(en) wurden nicht aufbewahrt, von {first} bis {last}.\n" +
				"Änderungen zwischen {from} und {until} lassen sich nicht auf einen Zeitpunkt wiederherstellen. Wiederherstellungen vor {from} (aus dem älteren Backup) und nach {until} funktionieren. " +
				"Die täglichen Backups sind nicht betroffen.",
		},
	})
	alerts.Define(alerts.Def{
		Key: KeyArchiveFailing, Path: "/admin/backups",
		EN: alerts.Text{
			Title: "WAL archiving is failing",
			Body:  "{detail}\nUntil this is fixed, a disk loss loses the changes since {since}.",
		},
		DE: alerts.Text{
			Title: "Die WAL-Archivierung schlägt fehl",
			Body:  "{detail}\nSolange das nicht behoben ist, gehen bei einem Datenträgerausfall die Änderungen seit {since} verloren.",
		},
	})
	alerts.Define(alerts.Def{
		Key: KeyBaseBackupFailed, Path: "/admin/backups",
		EN: alerts.Text{
			Title: "A base backup failed",
			Body:  "The {trigger} base backup that started at {started} failed: {error}\nPoint-in-time restores keep using the older base backups until one succeeds.",
		},
		DE: alerts.Text{
			Title: "Ein Basis-Backup ist fehlgeschlagen",
			Body:  "Das Basis-Backup ({trigger}), das um {started} begann, ist fehlgeschlagen: {error}\nWiederherstellungen auf einen Zeitpunkt nutzen die älteren Basis-Backups, bis eines gelingt.",
		},
	})
	alerts.Define(alerts.Def{
		Key: KeyEnabled, Path: "/admin/backups",
		EN: alerts.Text{
			Title: "Point-in-time recovery is now on",
			Body:  "PostgreSQL hands its WAL to DeskDB, which ships it to the backup targets ({targets}). The first base backup runs now; from its end on, the database can be restored to any moment.",
		},
		DE: alerts.Text{
			Title: "Die Wiederherstellung auf einen Zeitpunkt ist jetzt an",
			Body:  "PostgreSQL übergibt sein WAL an DeskDB, das es zu den Backup-Zielen bringt ({targets}). Das erste Basis-Backup läuft jetzt; ab seinem Ende lässt sich die Datenbank auf jeden Zeitpunkt wiederherstellen.",
		},
	})
}
