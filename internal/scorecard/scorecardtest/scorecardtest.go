// Package scorecardtest runs scorecard checks against a test database, for
// the tests of the modules that define them.
package scorecardtest

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/testutil"
)

// Card evaluates a set of checks against an empty test database.
type Card struct {
	T        *testing.T
	Pool     *pgxpool.Pool
	Cfg      *kernel.Config
	Settings *settings.Store
	Env      *scorecard.CheckEnv
	SC       *scorecard.Scorecard
}

// New resets the test database and returns a card with checks. The settings
// store has the instance settings and those that define adds.
func New(t *testing.T, checks []scorecard.Check, define ...func(*settings.Store)) *Card {
	t.Helper()
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	cfg := testutil.Config(t, pool)
	st := settings.New(pool, nil)
	settings.DefineInstance(st)
	for _, d := range define {
		d(st)
	}
	sc := scorecard.New()
	sc.Add(checks...)
	return &Card{
		T: t, Pool: pool, Cfg: cfg, Settings: st, SC: sc,
		Env: &scorecard.CheckEnv{Pool: pool, Cfg: cfg, Settings: st, Version: "1.2.3"},
	}
}

// Run evaluates the card and returns the outcome of check id, failing the
// test when the row is missing or incomplete.
func (c *Card) Run(id string) scorecard.Result {
	c.T.Helper()
	for _, r := range c.SC.Evaluate(context.Background(), c.Env) {
		if r.ID == id {
			if r.Why == "" || r.Title == "" || r.Detail == "" {
				c.T.Fatalf("%s: incomplete row %+v", id, r)
			}
			return scorecard.Result{Status: r.Status, Code: r.Code, Detail: r.Detail}
		}
	}
	c.T.Fatalf("no check %q", id)
	return scorecard.Result{}
}

// Want fails the test unless check id has status and code.
func (c *Card) Want(id string, status scorecard.Status, code string) {
	c.T.Helper()
	got := c.Run(id)
	if got.Status != status || got.Code != code {
		c.T.Fatalf("%s: got %s/%s (%s), want %s/%s", id, got.Status, got.Code, got.Detail, status, code)
	}
}

// Set changes a setting as an admin would.
func (c *Card) Set(key string, value any) {
	c.T.Helper()
	if err := c.Settings.Update(context.Background(), c.Actor(), map[string]any{key: value}); err != nil {
		c.T.Fatalf("set %s: %v", key, err)
	}
}

// Actor returns the id of a user to attribute settings changes to.
func (c *Card) Actor() uuid.UUID {
	c.T.Helper()
	var id uuid.UUID
	err := c.Pool.QueryRow(context.Background(), `SELECT id FROM deskdb.users WHERE email = 'actor@example.org'`).Scan(&id)
	if err != nil {
		id = testutil.NewUser(c.T, c.Pool, "actor@example.org", "Actor").ID
	}
	return id
}

// AddAdmin creates an admin.
func (c *Card) AddAdmin(email string) uuid.UUID {
	c.T.Helper()
	u := testutil.NewUser(c.T, c.Pool, email, email)
	if _, err := c.Pool.Exec(context.Background(), `UPDATE deskdb.users SET is_admin = true WHERE id = $1`, u.ID); err != nil {
		c.T.Fatal(err)
	}
	return u.ID
}

// GermanTitle returns the German title of check id among checks, and false
// when it has no German title and reason.
func GermanTitle(checks []scorecard.Check, id string) (string, bool) {
	for _, c := range checks {
		if c.ID == id && c.TitleDE != "" && c.WhyDE != "" {
			return c.TitleDE, true
		}
	}
	return "", false
}

// GermanFinding returns the German finding "id/code" among checks.
func GermanFinding(checks []scorecard.Check, key string) (scorecard.Finding, bool) {
	id, code, _ := strings.Cut(key, "/")
	for _, c := range checks {
		if c.ID == id {
			f, ok := c.FindingsDE[code]
			return f, ok
		}
	}
	return nil, false
}
