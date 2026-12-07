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
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/outbound"
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/settings"
)

const (
	kindScorecardTick = "scorecard.tick"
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
func (o *Ops) checkEnv() *scorecard.CheckEnv {
	return &scorecard.CheckEnv{Pool: o.pool, Cfg: o.cfg, Settings: o.store, Version: o.version, Schemes: o.schemes}
}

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
	return o.alertFailing(ctx, o.scorecard.Evaluate(ctx, o.checkEnv()))
}

// refreshUpdate looks up the latest release at most once a day, and only
// while the update check is enabled.
func (o *Ops) refreshUpdate(ctx context.Context) error {
	on, err := o.store.Bool(ctx, KeyUpdateCheck)
	if err != nil || !on || o.fetchLatest == nil {
		return err
	}
	var st updateState
	if _, err := settings.ReadState(ctx, o.pool, stateUpdate, &st); err != nil {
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
	return settings.WriteState(ctx, o.pool, stateUpdate, st)
}

// alertFailing raises the "scorecard.failing" alert while any check is
// failing, listing them, and clears it when none is (M5-S05). The alert store
// tells each channel at most once a day. The same run looks for dead jobs and
// pings the heartbeat URL.
func (o *Ops) alertFailing(ctx context.Context, rows []scorecard.ScorecardRow) error {
	if o.alerts == nil {
		return nil
	}
	var failing []scorecard.ScorecardRow
	for _, r := range rows {
		if r.Status == scorecard.StatusFailing {
			failing = append(failing, r)
		}
	}
	if len(failing) == 0 {
		if err := o.alerts.Clear(ctx, alerts.KeyScorecardFailing); err != nil {
			return err
		}
	} else {
		ids := make([]string, len(failing))
		for i, r := range failing {
			ids[i] = r.ID
		}
		list := func(rows []scorecard.ScorecardRow) string {
			lines := make([]string, len(rows))
			for i, r := range rows {
				lines[i] = "* " + r.Title + ": " + r.Detail
			}
			return strings.Join(lines, "\n")
		}
		if err := o.alerts.Raise(ctx, alerts.KeyScorecardFailing, alerts.SeverityWarning, map[string]any{
			"count": len(failing), alerts.MembersArg: ids, "items": list(failing), "items_de": list(o.scorecard.Localize(failing, "de")),
		}); err != nil {
			return err
		}
	}
	if err := o.alertDeadJobs(ctx); err != nil {
		return err
	}
	if err := o.alertChecksums(ctx, rows); err != nil { // M5-S02
		return err
	}
	if err := o.alertMaintain(ctx); err != nil { // M5 review S1
		return err
	}
	o.alerts.Heartbeat(ctx)
	return nil
}

// alertDeadJobs raises "jobs.dead" while jobs are dead and clears it when the
// admin has retried or discarded them all.
func (o *Ops) alertDeadJobs(ctx context.Context) error {
	var dead int
	if err := o.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.jobs WHERE state = 'dead'`).Scan(&dead); err != nil {
		return err
	}
	if dead == 0 {
		return o.alerts.Clear(ctx, alerts.KeyJobsDead)
	}
	return o.alerts.Raise(ctx, alerts.KeyJobsDead, alerts.SeverityWarning, map[string]any{"count": dead})
}

// registerScorecardJob schedules the recurring job. It is a no-op without a
// queue.
func (o *Ops) registerScorecardJob() error {
	if o.queue == nil {
		return nil
	}
	kind := jobs.Register(o.queue, kindScorecardTick, jobs.KindOptions{MaxAttempts: 1, Timeout: time.Minute, Priority: 10, ReadOnly: jobs.ReadOnlyKeep},
		func(ctx context.Context, _ jobs.Job[struct{}]) error { return o.RunScorecardTick(ctx) })
	return kind.Every("scorecard-tick", "@every 10m", struct{}{})
}
