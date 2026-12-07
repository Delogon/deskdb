package auditchain

import "github.com/Delogon/deskdb/internal/alerts"

// The daily anchor is an informational alert: it is sent to the configured
// channels, so the operator keeps a line to compare the log against.
func init() {
	alerts.Define(alerts.Def{
		Key: KeyAnchor, Path: "/admin/scorecard",
		EN: alerts.Text{
			Title: "Audit log anchor",
			Body:  "The audit log has {rows} stored events. Its chain head at {at} is position {seq}, hash {head}.\nKeep this line: if the log is ever tampered with, `deskdb audit verify` compares the log against it.",
		},
		DE: alerts.Text{
			Title: "Anker des Audit-Protokolls",
			Body:  "Das Audit-Protokoll enthält {rows} gespeicherte Ereignisse. Sein Kettenkopf um {at} ist Position {seq}, Hash {head}.\nBewahren Sie diese Zeile auf: Wurde das Protokoll manipuliert, vergleicht `deskdb audit verify` es damit.",
		},
	})
}
