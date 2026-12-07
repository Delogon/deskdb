package tables

// M6-A21: personal data (docs/admin/protection.md, "Personal data"). A row of
// advice, never a failure: a base with fields that look like personal data
// and none flagged. The row about tokens with the capability personal is
// internal/auth's.

import (
	"context"
	"fmt"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/scorecard"
)

// ScorecardChecks is the row "personal_unflagged".
func ScorecardChecks() []scorecard.Check {
	return []scorecard.Check{
		{
			ID: "personal_unflagged", Title: "Bases with personal data have it flagged",
			Why: "DeskDB protects personal data only where a field or table is flagged: from members without the permission, from tokens without the capability, from the AI provider and from SQL. A base with e-mail, phone or birthday fields and no flag protects none of it.",
			Fix: scorecard.ScorecardFix{Section: "workspaces"}, Run: checkPersonalUnflagged,

			TitleDE: "Bases mit personenbezogenen Daten haben sie markiert",
			WhyDE:   "DeskDB schützt personenbezogene Daten nur dort, wo ein Feld oder eine Tabelle markiert ist: vor Mitgliedern ohne die Berechtigung, vor Tokens ohne die Fähigkeit, vor dem KI-Anbieter und vor SQL. Eine Base mit E-Mail-, Telefon- oder Geburtstagsfeldern ohne Markierung schützt nichts davon.",
			FindingsDE: map[string]scorecard.Finding{
				"none":      scorecard.Plain("Keine Base hat Felder, die nach personenbezogenen Daten aussehen, ohne dass etwas markiert ist."),
				"unflagged": scorecard.Format("%v Base(s) haben Felder, die nach personenbezogenen Daten aussehen (E-Mail-Adresse, Telefonnummer, Geburtstag), und nichts darin ist markiert. Prüfen Sie sie auf der Seite „Personenbezogene Daten“ der Base und markieren Sie, was personenbezogen ist."),
			},
		},
	}
}

// personalUnflagged counts the bases that have fields which look like
// personal data while nothing in the base is flagged.
func personalUnflagged(ctx context.Context, e *scorecard.CheckEnv) (int, error) {
	rows, err := e.Pool.Query(ctx, `
		SELECT t.base_id, f.name, f.type
		FROM deskdb.fields f
		JOIN deskdb.tables t ON t.id = f.table_id AND t.deleted_at IS NULL
		JOIN deskdb.bases b ON b.id = t.base_id AND b.deleted_at IS NULL
		WHERE f.deleted_at IS NULL AND NOT f.not_personal
		  AND NOT EXISTS (
		      SELECT 1 FROM deskdb.tables t2 WHERE t2.base_id = t.base_id AND t2.deleted_at IS NULL AND t2.personal_data)
		  AND NOT EXISTS (
		      SELECT 1 FROM deskdb.fields f2 JOIN deskdb.tables t3 ON t3.id = f2.table_id
		      WHERE t3.base_id = t.base_id AND t3.deleted_at IS NULL AND f2.deleted_at IS NULL AND f2.personal_data)`)
	if err != nil {
		return 0, fmt.Errorf("tables: read fields that look personal: %w", err)
	}
	defer rows.Close()
	bases := map[string]bool{}
	for rows.Next() {
		var base, name, typ string
		if err := rows.Scan(&base, &name, &typ); err != nil {
			return 0, fmt.Errorf("tables: read fields that look personal: %w", err)
		}
		if PersonalSuggestion(name, fieldtypes.ID(typ)) != "" {
			bases[base] = true
		}
	}
	return len(bases), rows.Err()
}

func checkPersonalUnflagged(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	n, err := personalUnflagged(ctx, env)
	if err != nil {
		return scorecard.Result{}, err
	}
	return decidePersonalUnflagged(n)
}

func decidePersonalUnflagged(unflagged int) (scorecard.Result, error) {
	if unflagged > 0 {
		return scorecard.Found(scorecard.StatusWarning, "unflagged", fmt.Sprintf("%d base(s) have fields that look like personal data (an e-mail address, a phone number, a birthday) and nothing in them is flagged. Review them on the base's personal data page and flag what is personal.", unflagged), unflagged)
	}
	return scorecard.Pass("none", "No base has fields that look like personal data without any flag.")
}
