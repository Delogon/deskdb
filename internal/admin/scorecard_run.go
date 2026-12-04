package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/outbound"
)

const (
	kindScorecardTick = "scorecard.tick"
	// alertEvery is the least time between two alerts about one check.
	alertEvery = 24 * time.Hour
	// updateEvery is how often the latest release is looked up when update
	// checks are on; updateRetry is the wait after a failed look-up.
	updateEvery = 24 * time.Hour
	updateRetry = time.Hour
	// ReleasesURL is the only address an enabled update check calls: the
	// GitHub releases API of the project. Nothing about the instance is sent.
	ReleasesURL = "https://api.github.com/repos/Delogon/deskdb/releases/latest"
)

var releasePattern = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)

// validRelease reports whether v is a release number such as 1.2.3 or v1.2.3
// rather than a development build.
func validRelease(v string) bool { return releasePattern.MatchString(v) }

func releaseParts(v string) [3]int {
	var out [3]int
	if m := releasePattern.FindStringSubmatch(v); m != nil {
		for i := range out {
			out[i], _ = strconv.Atoi(m[i+1])
		}
	}
	return out
}

// newerRelease reports whether latest is a later release than current.
func newerRelease(latest, current string) bool {
	if !validRelease(latest) {
		return false
	}
	a, b := releaseParts(latest), releaseParts(current)
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

// UpdateFetcher looks up the tag of the latest release.
type UpdateFetcher func(ctx context.Context) (string, error)

// githubFetcher asks the GitHub releases API through the outbound client, so
// the guard against private addresses and the size limit apply.
func githubFetcher(client *outbound.Client, version string) UpdateFetcher {
	return func(ctx context.Context) (string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ReleasesURL, nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", "deskdb/"+version)
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("GitHub answered %s", resp.Status)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return "", err
		}
		var rel struct {
			Tag string `json:"tag_name"`
		}
		if err := json.Unmarshal(body, &rel); err != nil || rel.Tag == "" {
			return "", errors.New("GitHub's answer has no release tag")
		}
		return rel.Tag, nil
	}
}

// checkEnv is the environment of the checks in the running server.
func (o *Ops) checkEnv() *CheckEnv {
	return &CheckEnv{Pool: o.pool, Cfg: o.cfg, Settings: o.store, Version: o.version, Schemes: o.schemes}
}

// Scorecard returns the registry, so that a module can add its own checks.
func (o *Ops) Scorecard() *Scorecard { return o.scorecard }

// SetUpdateFetcher replaces how the latest release is looked up. Tests use it
// to stay off the network.
func (o *Ops) SetUpdateFetcher(f UpdateFetcher) { o.fetchLatest = f }

// RunScorecardTick is what the recurring job does: refresh the update check
// when it is on and due, evaluate the scorecard and tell the admins about
// checks that turned failing.
func (o *Ops) RunScorecardTick(ctx context.Context) error {
	if err := o.refreshUpdate(ctx); err != nil {
		return err
	}
	return o.alertFailing(ctx, o.scorecard.Evaluate(ctx, o.checkEnv()), time.Now())
}

// refreshUpdate looks up the latest release at most once a day, and only
// while the update check is enabled.
func (o *Ops) refreshUpdate(ctx context.Context) error {
	on, err := o.store.Bool(ctx, KeyUpdateCheck)
	if err != nil || !on || o.fetchLatest == nil {
		return err
	}
	var st updateState
	if _, err := readState(ctx, o.pool, stateUpdate, &st); err != nil {
		return err
	}
	wait := updateEvery
	if st.Error != "" {
		wait = updateRetry
	}
	if time.Since(st.CheckedAt) < wait {
		return nil
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	tag, ferr := o.fetchLatest(fetchCtx)
	st = updateState{Latest: tag, CheckedAt: time.Now()}
	if ferr != nil {
		st.Latest, st.Error = "", trim(ferr.Error(), 300)
	}
	return writeState(ctx, o.pool, stateUpdate, st)
}

// alertFailing e-mails the admins about each check that is failing now and was
// not at the last look, never about the same check twice within a day.
func (o *Ops) alertFailing(ctx context.Context, rows []ScorecardRow, now time.Time) error {
	state := alertState{}
	if _, err := readState(ctx, o.pool, stateAlerts, &state); err != nil {
		return err
	}
	if state == nil {
		state = alertState{}
	}
	var fresh []ScorecardRow
	for _, r := range rows {
		prev := state[r.ID]
		entry := alertEntry{Status: r.Status, NotifiedAt: prev.NotifiedAt}
		if r.Status == StatusFailing && prev.Status != StatusFailing && now.Sub(prev.NotifiedAt) >= alertEvery {
			fresh = append(fresh, r)
			entry.NotifiedAt = now
		}
		state[r.ID] = entry
	}
	return pgx.BeginFunc(ctx, o.pool, func(tx pgx.Tx) error {
		if len(fresh) > 0 && o.mail != nil {
			if err := o.mailAdmins(ctx, tx, fresh); err != nil {
				return err
			}
		}
		raw, err := json.Marshal(state)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO deskdb.instance_settings (key, value) VALUES ($1, $2)
			ON CONFLICT (key) DO UPDATE SET value = $2, updated_at = now()`, stateAlerts, raw)
		return err
	})
}

// mailAdmins queues one message per active admin that lists the checks.
// (The notification inbox is per workspace, so an instance-wide alert goes by
// e-mail, like a failed backup does.)
func (o *Ops) mailAdmins(ctx context.Context, tx pgx.Tx, rows []ScorecardRow) error {
	type recipient struct{ email, name, locale string }
	var admins []recipient
	q, err := tx.Query(ctx, `SELECT email, name, locale FROM deskdb.users WHERE is_admin AND disabled_at IS NULL ORDER BY created_at`)
	if err != nil {
		return err
	}
	for q.Next() {
		var a recipient
		if err := q.Scan(&a.email, &a.name, &a.locale); err != nil {
			q.Close()
			return err
		}
		admins = append(admins, a)
	}
	q.Close()
	if err := q.Err(); err != nil {
		return err
	}
	for _, a := range admins {
		lang := mail.Lang(a.locale)
		items := make([]map[string]string, 0, len(rows))
		for _, r := range LocalizeRows(rows, lang) {
			items = append(items, map[string]string{"Title": r.Title, "Detail": r.Detail})
		}
		if _, err := o.mail.Send(ctx, tx, mail.Message{
			To: a.email, Template: "scorecard_alert", Lang: lang,
			Data: map[string]any{"Name": a.name, "Items": items, "Count": len(items), "Path": "/admin/scorecard"},
		}); err != nil {
			return err
		}
	}
	return nil
}

// registerScorecardJob schedules the recurring job. It is a no-op without a
// queue.
func (o *Ops) registerScorecardJob() error {
	if o.queue == nil {
		return nil
	}
	kind := jobs.Register(o.queue, kindScorecardTick, jobs.KindOptions{MaxAttempts: 1, Timeout: time.Minute, Priority: 10},
		func(ctx context.Context, _ jobs.Job[struct{}]) error { return o.RunScorecardTick(ctx) })
	return kind.Every("scorecard-tick", "@every 10m", struct{}{})
}
