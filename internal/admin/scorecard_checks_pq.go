package admin

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/scorecard"
)

// PostQuantumChecks is the row "post_quantum_transport" (M5-S15).
func PostQuantumChecks() []scorecard.Check {
	return []scorecard.Check{{
		ID: "post_quantum_transport", Title: "Outbound connections use a post-quantum hybrid key exchange",
		Why: "Recorded traffic can be decrypted later by a quantum computer unless the key exchange is a hybrid (X25519MLKEM768). " +
			"DeskDB offers it on every outbound connection; the other side decides. Local sockets need none.",
		Fix: scorecard.ScorecardFix{Section: "encryption"}, Run: checkPostQuantum,

		TitleDE: "Ausgehende Verbindungen nutzen einen hybriden Post-Quanten-Schlüsselaustausch",
		WhyDE: "Mitgeschnittener Datenverkehr lässt sich später mit einem Quantencomputer entschlüsseln, wenn der Schlüsselaustausch nicht hybrid ist (X25519MLKEM768). " +
			"DeskDB bietet ihn bei jeder ausgehenden Verbindung an; die Gegenseite entscheidet. Lokale Sockets brauchen keinen.",
		FindingsDE: map[string]scorecard.Finding{
			"offline":   scorecard.Plain("Nur ein laufender Server kann das beurteilen; öffnen Sie die Einrichtungsprüfung im Adminbereich."),
			"none_seen": scorecard.Plain("Es wurde noch keine ausgehende Verbindung beobachtet. Der Schlüsselaustausch jeder Verbindung wird bei der ersten Nutzung festgehalten."),
			"refused":   scorecard.Format("Verbindungen wurden am letzten Tag abgelehnt, weil „Hybrid verlangen“ an ist und die Gegenseite keine Hybridgruppe anbietet: %v."),
			"classical": scorecard.Format("%v Ziel(e) haben nur einen klassischen Schlüsselaustausch ausgehandelt: %v. Bitten Sie den Betreiber, X25519MLKEM768 zu aktivieren, oder nehmen Sie es in Kauf."),
			"ok":        scorecard.Format("Jedes beobachtete Ziel hat einen hybriden Schlüsselaustausch ausgehandelt (%v) oder ist lokal (%v)."),
		},
	}}
}

// pqRecent is how long a refusal keeps the row at a warning.
const pqRecent = 24 * time.Hour

func checkPostQuantum(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	if env.Pool == nil {
		return scorecard.Found(scorecard.StatusSkipped, "offline", "Only a running server can tell; open the setup scorecard in the admin panel.")
	}
	dests, err := encryptionDestinations(ctx, env.Pool)
	if err != nil {
		return scorecard.Result{}, err
	}
	var hybrid, local int
	var classical, refused []string
	for _, d := range dests {
		name := d.Class + " " + d.Destination
		if d.RefusedAt != nil && env.At().Sub(*d.RefusedAt) < pqRecent {
			refused = append(refused, name)
		}
		switch d.Kind {
		case "hybrid":
			hybrid++
		case "local":
			local++
		case "classical":
			classical = append(classical, name+" ("+d.Group+")")
		}
	}
	switch {
	case len(dests) == 0:
		return scorecard.Found(scorecard.StatusSkipped, "none_seen", "No outbound connection has been seen yet. The key exchange of each is recorded when it is first used.")
	case len(refused) > 0:
		list := strings.Join(refused, ", ")
		return scorecard.Found(scorecard.StatusWarning, "refused", fmt.Sprintf("Connections were refused in the last day because \"require hybrid\" is on and the other side offers no hybrid group: %s.", list), list)
	case len(classical) > 0:
		list := strings.Join(classical, ", ")
		return scorecard.Found(scorecard.StatusWarning, "classical", fmt.Sprintf("%d destination(s) negotiated only a classical key exchange: %s. Ask the operator to enable X25519MLKEM768, or accept it.", len(classical), list), len(classical), list)
	}
	return scorecard.Pass("ok", fmt.Sprintf("Every destination seen negotiated a hybrid key exchange (%d), or is local (%d).", hybrid, local), hybrid, local)
}
