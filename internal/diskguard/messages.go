package diskguard

import "github.com/Delogon/deskdb/internal/alerts"

// Keys of the alerts the guard raises.
const (
	KeyWarning  = "disk.warning"
	KeyCritical = "disk.critical"
)

func init() {
	alerts.Define(alerts.Def{
		Key: KeyWarning, Path: "/admin/disk",
		EN: alerts.Text{
			Title: "Disk space is running low",
			Body:  "Free space is below the warning line:\n{volumes}\nFree some space or add disk before the instance goes read-only.",
		},
		DE: alerts.Text{
			Title: "Der Speicherplatz wird knapp",
			Body:  "Der freie Platz liegt unter der Warnschwelle:\n{volumes_de}\nSchaffen Sie Platz oder erweitern Sie den Datenträger, bevor die Instanz schreibgeschützt wird.",
		},
	})
	alerts.Define(alerts.Def{
		Key: KeyCritical, Path: "/admin/disk",
		EN: alerts.Text{
			Title: "Disk full: the instance is read-only",
			Body:  "Free space is below the critical line, so changes are refused and background jobs that write are paused:\n{volumes}\nFree space (delete old backups or files, grow the disk); read-only mode ends by itself once free space is above the warning line. In an emergency, release the ballast file (admin panel, or `deskdb ballast release`).",
		},
		DE: alerts.Text{
			Title: "Datenträger voll: Die Instanz ist schreibgeschützt",
			Body:  "Der freie Platz liegt unter der kritischen Schwelle. Änderungen werden abgelehnt und schreibende Hintergrundaufgaben pausieren:\n{volumes_de}\nSchaffen Sie Platz (alte Backups oder Dateien löschen, Datenträger vergrößern); der Schreibschutz endet von selbst, sobald der freie Platz über der Warnschwelle liegt. Im Notfall geben Sie die Ballastdatei frei (Admin-Bereich oder `deskdb ballast release`).",
		},
	})
}
