// Package scorecard is the setup scorecard (#88, docs/ADMIN.md): one row per
// check of what still needs an administrator's attention. The module that
// owns the data a check reads defines the check, with its German text, and
// the wiring adds it with Scorecard.Add in the order the rows are shown. The
// admin panel and `deskdb doctor` evaluate the same registry; a check reads
// only the database, the configuration and the in-process counters in
// CheckEnv, and never calls out to the network.
package scorecard

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/settings"
)

// Status is the outcome of one check.
type Status string

// The outcomes. Skipped is a check that does not apply (an update check that
// is off, or a fact only a running server knows); it never counts as a
// problem.
const (
	StatusPass    Status = "pass"
	StatusWarning Status = "warning"
	StatusFailing Status = "failing"
	StatusSkipped Status = "skipped"
)

// ScorecardFix says where to repair a check.
type ScorecardFix struct {
	Section string `json:"section,omitempty" doc:"The admin panel section to open, such as email."`
	Setting string `json:"setting,omitempty" doc:"The exact setting or environment variable, such as DESKDB_PUBLIC_ORIGIN."`
	// Action names a one-click step the scorecard itself offers.
	Action string `json:"action,omitempty" enum:"download_recovery_kit,enable_update_check,reindex_collation" doc:"A step the scorecard offers itself."`
}

// Result is what a check found.
type Result struct {
	Status Status
	// Code is a short stable name for the finding, so that the web app can
	// show a translated sentence.
	Code string
	// Detail is the finding in English, with the numbers in it.
	Detail string
	// Args are the values the finding mentions, in the order the translated
	// sentences (Check.FindingsDE) use them.
	Args []any
}

// Check is one row of the scorecard.
type Check struct {
	ID    string
	Title string
	// Why says why it matters.
	Why string
	Fix ScorecardFix
	Run func(ctx context.Context, env *CheckEnv) (Result, error)
	// TitleDE and WhyDE are Title and Why in German; empty keeps the English.
	TitleDE, WhyDE string
	// FindingsDE writes a finding in German from its Result.Args, by
	// Result.Code. A code without an entry keeps its English Detail.
	FindingsDE map[string]Finding
}

// CheckEnv is everything a check may read.
type CheckEnv struct {
	Pool     *pgxpool.Pool
	Cfg      *kernel.Config
	Settings *settings.Store
	Version  string
	// Schemes counts how requests arrived. Nil outside a running server
	// (`deskdb doctor`).
	Schemes *httpx.SchemeStats
	// Now is the time the evaluation is for. Zero means the current time.
	Now time.Time
}

// At is the time the evaluation is for: Now, or the current time when Now
// is zero.
func (e *CheckEnv) At() time.Time {
	if e.Now.IsZero() {
		return time.Now()
	}
	return e.Now
}

// ScorecardRow is a check with its outcome.
type ScorecardRow struct {
	ID     string       `json:"id"`
	Title  string       `json:"title"`
	Why    string       `json:"why" doc:"Why it matters."`
	Status Status       `json:"status" enum:"pass,warning,failing,skipped"`
	Code   string       `json:"code" doc:"A stable name for the finding."`
	Detail string       `json:"detail" doc:"What was found. English, or German when the request asks for it with Accept-Language."`
	Fix    ScorecardFix `json:"fix"`
	// Args are the finding's values, kept so that the row can be written in
	// another language.
	Args []any `json:"-"`
}

// Scorecard is the registry of checks.
type Scorecard struct {
	mu     sync.RWMutex
	checks []Check
}

// New returns an empty registry.
func New() *Scorecard { return &Scorecard{} }

// Add registers checks, after the ones already there. The wiring calls it
// once at start; an empty or repeated ID is a programming error and panics.
func (s *Scorecard) Add(checks ...Check) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range checks {
		if c.ID == "" || c.Run == nil {
			panic("scorecard: a check needs an ID and a Run function")
		}
		for _, have := range s.checks {
			if have.ID == c.ID {
				panic("scorecard: the check " + c.ID + " is registered twice")
			}
		}
		s.checks = append(s.checks, c)
	}
}

// Checks returns the registered checks in order.
func (s *Scorecard) Checks() []Check {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Check(nil), s.checks...)
}

// Evaluate runs every check. A check that cannot run is a warning that says
// so; it never stops the others.
func (s *Scorecard) Evaluate(ctx context.Context, env *CheckEnv) []ScorecardRow {
	checks := s.Checks()
	rows := make([]ScorecardRow, 0, len(checks))
	for _, c := range checks {
		res, err := c.Run(ctx, env)
		if err != nil {
			res = Result{Status: StatusWarning, Code: "error", Detail: "The check could not run: " + err.Error(), Args: []any{err.Error()}}
		}
		rows = append(rows, ScorecardRow{
			ID: c.ID, Title: c.Title, Why: c.Why, Status: res.Status, Code: res.Code, Detail: res.Detail, Fix: c.Fix, Args: res.Args,
		})
	}
	return rows
}

// ScorecardSummary counts rows by status.
type ScorecardSummary struct {
	Pass    int `json:"pass"`
	Warning int `json:"warning"`
	Failing int `json:"failing"`
	Skipped int `json:"skipped"`
}

// Summarize counts the rows.
func Summarize(rows []ScorecardRow) ScorecardSummary {
	var s ScorecardSummary
	for _, r := range rows {
		switch r.Status {
		case StatusPass:
			s.Pass++
		case StatusWarning:
			s.Warning++
		case StatusFailing:
			s.Failing++
		default:
			s.Skipped++
		}
	}
	return s
}

// Text renders rows as the lines `deskdb doctor` prints.
func Text(rows []ScorecardRow) string {
	var out string
	mark := map[Status]string{StatusPass: "PASS", StatusWarning: "WARN", StatusFailing: "FAIL", StatusSkipped: "SKIP"}
	for _, r := range rows {
		out += fmt.Sprintf("[%s] %s: %s\n", mark[r.Status], r.Title, r.Detail)
		if r.Status == StatusWarning || r.Status == StatusFailing {
			out += "       why: " + r.Why + "\n"
			switch {
			case r.Fix.Setting != "":
				out += "       fix: " + r.Fix.Setting + "\n"
			case r.Fix.Section != "":
				out += "       fix: admin panel, section " + r.Fix.Section + "\n"
			}
		}
	}
	s := Summarize(rows)
	return out + fmt.Sprintf("\n%d passed, %d warnings, %d failing, %d skipped\n", s.Pass, s.Warning, s.Failing, s.Skipped)
}

// Pass is a passing result. The values the finding mentions go in args, in
// the order the check's German sentence expects them.
func Pass(code, detail string, args ...any) (Result, error) {
	return Result{Status: StatusPass, Code: code, Detail: detail, Args: args}, nil
}

// Found is a result with the given status.
func Found(status Status, code, detail string, args ...any) (Result, error) {
	return Result{Status: status, Code: code, Detail: detail, Args: args}, nil
}
