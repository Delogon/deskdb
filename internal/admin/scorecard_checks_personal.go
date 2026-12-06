package admin

// M6-A21: personal data (docs/admin/protection.md, "Personal data"). Two
// rows of advice, never failures: a base with fields that look like personal
// data and none flagged, and a token with the capability personal that has
// not been used for 30 days. Registered in builtinChecks() by personalChecks().

import (
	"context"
	"fmt"
	"time"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

const personalIdleAfter = 30 * 24 * time.Hour

func personalChecks() []Check {
	return []Check{
		{
			ID: "personal_unflagged", Title: "Bases with personal data have it flagged",
			Why: "DeskDB protects personal data only where a field or table is flagged: from members without the permission, from tokens without the capability, from the AI provider and from SQL. A base with e-mail, phone or birthday fields and no flag protects none of it.",
			Fix: ScorecardFix{Section: "workspaces"}, Run: checkPersonalUnflagged,
		},
		{
			ID: "personal_idle_token", Title: "Tokens that may see personal data are in use",
			Why: "A token with the capability to see personal data that has not been used for 30 days is access nobody needs. Revoke it, and create a new one when it is needed again.",
			Fix: ScorecardFix{Section: "agents"}, Run: checkPersonalIdleToken,
		},
	}
}

// personalFacts are what the schema and the token table say.
type personalFacts struct {
	// UnflaggedBases counts bases that have fields which look like personal
	// data while nothing in the base is flagged.
	UnflaggedBases int
	// IdleTokens counts working tokens with the capability personal that
	// have not been used for 30 days.
	IdleTokens int
}

func (e *CheckEnv) personalUnflagged(ctx context.Context) (int, error) {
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
		return 0, fmt.Errorf("admin: read fields that look personal: %w", err)
	}
	defer rows.Close()
	bases := map[string]bool{}
	for rows.Next() {
		var base, name, typ string
		if err := rows.Scan(&base, &name, &typ); err != nil {
			return 0, fmt.Errorf("admin: read fields that look personal: %w", err)
		}
		if tables.PersonalSuggestion(name, fieldtypes.ID(typ)) != "" {
			bases[base] = true
		}
	}
	return len(bases), rows.Err()
}

func (e *CheckEnv) personalFacts(ctx context.Context, now time.Time) (personalFacts, error) {
	var f personalFacts
	var err error
	if f.UnflaggedBases, err = e.personalUnflagged(ctx); err != nil {
		return f, err
	}
	err = e.Pool.QueryRow(ctx, `
		SELECT count(*) FROM deskdb.api_tokens
		WHERE revoked_at IS NULL AND expires_at > $1
		  AND coalesce(last_used_at, created_at) < $2
		  AND EXISTS (SELECT 1 FROM jsonb_array_elements(grants) g WHERE g->'capabilities' ? 'personal')`,
		now, now.Add(-personalIdleAfter)).Scan(&f.IdleTokens)
	if err != nil {
		return f, fmt.Errorf("admin: read idle personal tokens: %w", err)
	}
	return f, nil
}

func checkPersonalUnflagged(ctx context.Context, env *CheckEnv) (Result, error) {
	n, err := env.personalUnflagged(ctx)
	if err != nil {
		return Result{}, err
	}
	return decidePersonalUnflagged(personalFacts{UnflaggedBases: n})
}

func decidePersonalUnflagged(f personalFacts) (Result, error) {
	if f.UnflaggedBases > 0 {
		return res(StatusWarning, "unflagged", fmt.Sprintf("%d base(s) have fields that look like personal data (an e-mail address, a phone number, a birthday) and nothing in them is flagged. Review them on the base's personal data page and flag what is personal.", f.UnflaggedBases), f.UnflaggedBases)
	}
	return pass("none", "No base has fields that look like personal data without any flag.")
}

func checkPersonalIdleToken(ctx context.Context, env *CheckEnv) (Result, error) {
	f, err := env.personalFacts(ctx, env.now())
	if err != nil {
		return Result{}, err
	}
	return decidePersonalIdleToken(f)
}

func decidePersonalIdleToken(f personalFacts) (Result, error) {
	if f.IdleTokens > 0 {
		return res(StatusWarning, "idle", fmt.Sprintf("%d token(s) that may see personal data have not been used for 30 days. Revoke them.", f.IdleTokens), f.IdleTokens)
	}
	return pass("none", "Every token that may see personal data was used within the last 30 days.")
}

// The German texts. They are added here, not in scorecard_i18n.go, because
// the file of the other rows has no slot for this item.
func init() {
	scorecardDE["personal_unflagged"] = scorecardText{"Bases mit personenbezogenen Daten haben sie markiert",
		"DeskDB schützt personenbezogene Daten nur dort, wo ein Feld oder eine Tabelle markiert ist: vor Mitgliedern ohne die Berechtigung, vor Tokens ohne die Fähigkeit, vor dem KI-Anbieter und vor SQL. Eine Base mit E-Mail-, Telefon- oder Geburtstagsfeldern ohne Markierung schützt nichts davon."}
	scorecardDE["personal_idle_token"] = scorecardText{"Tokens, die personenbezogene Daten sehen dürfen, werden genutzt",
		"Ein Token mit der Fähigkeit, personenbezogene Daten zu sehen, das 30 Tage nicht genutzt wurde, ist Zugriff, den niemand braucht. Widerrufen Sie es und legen Sie bei Bedarf ein neues an."}
	scorecardFindingsDE["personal_unflagged/none"] = plain("Keine Base hat Felder, die nach personenbezogenen Daten aussehen, ohne dass etwas markiert ist.")
	scorecardFindingsDE["personal_unflagged/unflagged"] = format("%v Base(s) haben Felder, die nach personenbezogenen Daten aussehen (E-Mail-Adresse, Telefonnummer, Geburtstag), und nichts darin ist markiert. Prüfen Sie sie auf der Seite „Personenbezogene Daten“ der Base und markieren Sie, was personenbezogen ist.")
	scorecardFindingsDE["personal_idle_token/none"] = plain("Jedes Token, das personenbezogene Daten sehen darf, wurde in den letzten 30 Tagen genutzt.")
	scorecardFindingsDE["personal_idle_token/idle"] = format("%v Token, die personenbezogene Daten sehen dürfen, wurden 30 Tage nicht genutzt. Widerrufen Sie sie.")
}
