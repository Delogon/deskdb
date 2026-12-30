package app

import (
	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/ai"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/backup/backupops"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/mcp"
	"github.com/Delogon/deskdb/internal/pitr"
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/sqlaccess"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
)

// NewScorecard returns the setup scorecard (#88) with the checks of every
// module, each defined by the module that owns the data it reads, in the
// order the admin panel and `deskdb doctor` show the rows. The web app
// translates rows by their id and code, so ids, codes and this order stay.
func NewScorecard() *scorecard.Scorecard {
	sc := scorecard.New()
	for _, checks := range [][]scorecard.Check{
		admin.EntryChecks(),           // public_origin, https_requests
		backupops.ScheduleChecks(),    // backups, backup_tools
		admin.AccessChecks(),          // secret_key, email, registration, admins
		auth.AdminChecks(),            // admin_2fa
		admin.PostgresChecks(),        // postgres
		jobs.ScorecardChecks(),        // dead_jobs
		admin.ServerChecks(),          // disk, updates
		admin.DatabaseChecks(),        // M5-S02
		admin.FilesystemChecks(),      // M5-S01
		backupops.StorageChecks(),     // M5-S04, M5-S07
		admin.RoleChecks(),            // M5-S09
		backupops.VerifyChecks(),      // M5-S06
		admin.TLSChecks(),             // M5-S16
		admin.PostQuantumChecks(),     // M5-S15
		pitr.ScorecardChecks(),        // M5-S12
		tablehealth.ScorecardChecks(), // M7-D01
		ai.ScorecardChecks(),          // M6-A05
		mcp.ScorecardChecks(),         // M6-A09
		sqlaccess.ScorecardChecks(),   // M6-A15
		tables.ScorecardChecks(),      // M6-A21
		auth.PersonalChecks(),         // M6-A21
		admin.PgConnChecks(),          // PC07
	} {
		sc.Add(checks...)
	}
	return sc
}
