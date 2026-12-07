package admin

import (
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/scorecard/scorecardtest"
)

// germanTitle returns the German title of a check of this package.
func germanTitle(id string) (string, bool) { return scorecardtest.GermanTitle(adminChecks(), id) }

// germanFinding returns the German finding "id/code" of a check of this package.
func germanFinding(key string) (scorecard.Finding, bool) {
	return scorecardtest.GermanFinding(adminChecks(), key)
}

func hasGermanFinding(key string) bool { _, ok := germanFinding(key); return ok }

func germanFindingOf(key string) scorecard.Finding { f, _ := germanFinding(key); return f }
