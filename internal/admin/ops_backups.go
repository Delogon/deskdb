package admin

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/admin/adminroute"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/backup/backupops"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Backups is the admin panel's Backups section (#83, docs/BACKUP.md):
// settings, "Back up now", the run history, download of a local archive and
// the restore command. Restore itself stays a CLI step.
type Backups struct {
	pool  *pgxpool.Pool
	sched *backupops.Scheduler
	log   *slog.Logger
}

// NewBackups creates the section.
func NewBackups(pool *pgxpool.Pool, sched *backupops.Scheduler, log *slog.Logger) *Backups {
	return &Backups{pool: pool, sched: sched, log: log}
}

// Register mounts the backup endpoints.
func (b *Backups) Register(srv *httpx.Server) {
	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/backups", "getAdminBackups",
			"The backup settings, which of them the environment sets, the next scheduled run and the run history"),
		adminroute.Guard(b.get))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPut, adminroute.Path+"/backups/settings", "updateAdminBackupSettings",
			"Change the backup schedule, target, retention and encryption. Credentials and the passphrase are stored encrypted."),
		adminroute.Guard(b.update))
	// M5-S07: further targets, and the wizard's test.
	httpx.Register(srv,
		adminroute.Operation(http.MethodPost, adminroute.Path+"/backups/targets/test", "testAdminBackupTarget",
			"Write a small object to a target, read it back and delete it; report the exact failure. Nothing is saved."),
		adminroute.Guard(b.testTarget))
	addTarget := adminroute.Operation(http.MethodPost, adminroute.Path+"/backups/targets", "createAdminBackupTarget",
		"Add a further backup target: every backup is also written to it")
	addTarget.DefaultStatus = http.StatusCreated
	httpx.Register(srv, addTarget, adminroute.Guard(b.createTarget))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPut, adminroute.Path+"/backups/targets/{targetId}", "updateAdminBackupTarget",
			"Change a further backup target. Secret fields left out keep their stored value."),
		adminroute.Guard(b.updateTarget))
	rmTarget := adminroute.Operation(http.MethodDelete, adminroute.Path+"/backups/targets/{targetId}", "deleteAdminBackupTarget",
		"Remove a further backup target from the list. Archives already on it are not touched.")
	rmTarget.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, rmTarget, adminroute.Guard(b.deleteTarget))
	run := adminroute.Operation(http.MethodPost, adminroute.Path+"/backups/runs", "startAdminBackup", "Back up now: start a backup in the background")
	run.DefaultStatus = http.StatusAccepted
	httpx.Register(srv, run, adminroute.Guard(b.start))
	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/backups/runs/{runId}/restore-command", "getAdminBackupRestoreCommand",
			"The exact deskdb restore command for an archive"),
		adminroute.Guard(b.command))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPost, adminroute.Path+"/backups/runs/{runId}/download-link", "createAdminBackupDownloadLink",
			"A short-lived link to download a local archive"),
		adminroute.Guard(b.link))
	dl := adminroute.Operation(http.MethodGet, adminroute.Path+"/backups/runs/{runId}/download", "downloadAdminBackup",
		"Download a local archive with a link from createAdminBackupDownloadLink")
	dl.Responses = map[string]*huma.Response{"200": {
		Description: "The archive",
		Content:     map[string]*huma.MediaType{"application/octet-stream": {Schema: &huma.Schema{Type: "string", Format: "binary"}}},
	}}
	srv.StreamOperation(dl, 0)
	httpx.Register(srv, dl, adminroute.Guard(b.download))
}

type backupsOutput struct{ Body backupops.BackupOverview }

func (b *Backups) get(ctx context.Context, _ *auth.Empty, _ auth.Actor) (*backupsOutput, error) {
	o, err := b.sched.Overview(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &backupsOutput{Body: o}, nil
}

type updateBackupsInput struct {
	Body backupops.BackupSettingsUpdate
}

func (b *Backups) update(ctx context.Context, in *updateBackupsInput, actor auth.Actor) (*backupsOutput, error) {
	// Where archives go, with which credentials and under which encryption
	// decides who can read them: changing it needs a recent sign-in (M5-S11).
	cur, err := b.sched.Overview(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	if changesTarget(cur.Settings, in.Body) {
		if err := auth.RequireRecent(actor); err != nil {
			return nil, httpx.Err(err)
		}
	}
	o, err := b.sched.Update(ctx, actor.UserID, in.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &backupsOutput{Body: o}, nil
}

type backupRunOutput struct{ Body backupops.BackupRun }

func (b *Backups) start(ctx context.Context, _ *auth.Empty, actor auth.Actor) (*backupRunOutput, error) {
	run, err := b.sched.RunNow(ctx, actor.UserID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &backupRunOutput{Body: run}, nil
}

type backupRunInput struct {
	RunID uuid.UUID `path:"runId"`
}

// BackupRestoreCommand is what an admin runs to restore an archive.
type BackupRestoreCommand struct {
	Command    string `json:"command" doc:"One or two shell lines. Run them on the server with DeskDB stopped."`
	Encryption string `json:"encryption" enum:"recovery_key,passphrase,instance_key,none"`
}

type restoreCommandOutput struct{ Body BackupRestoreCommand }

func (b *Backups) command(ctx context.Context, in *backupRunInput, _ auth.Actor) (*restoreCommandOutput, error) {
	run, err := b.sched.RunByID(ctx, in.RunID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	cmd, err := b.sched.RestoreCommand(ctx, run)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &restoreCommandOutput{Body: BackupRestoreCommand{Command: cmd, Encryption: run.Encryption}}, nil
}

// BackupDownloadLink is a signed link that works for a couple of minutes.
type BackupDownloadLink struct {
	URL       string    `json:"url" doc:"Open it in the browser with the same admin session."`
	ExpiresAt time.Time `json:"expiresAt"`
}

type downloadLinkOutput struct{ Body BackupDownloadLink }

func (b *Backups) link(ctx context.Context, in *backupRunInput, actor auth.Actor) (*downloadLinkOutput, error) {
	expires, sig, err := b.sched.DownloadLink(ctx, actor.UserID, in.RunID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &downloadLinkOutput{Body: BackupDownloadLink{
		URL:       adminroute.Path + "/backups/runs/" + in.RunID.String() + "/download?expires=" + strconv.FormatInt(expires.Unix(), 10) + "&signature=" + sig,
		ExpiresAt: expires,
	}}, nil
}

type downloadInput struct {
	RunID     uuid.UUID `path:"runId"`
	Expires   int64     `query:"expires"`
	Signature string    `query:"signature" maxLength:"128"`
}

func (b *Backups) download(ctx context.Context, in *downloadInput, actor auth.Actor) (*huma.StreamResponse, error) {
	r, run, size, err := b.sched.OpenDownload(ctx, actor.UserID, in.RunID, in.Expires, in.Signature)
	if err != nil {
		return nil, httpx.Err(err)
	}
	id := actor.UserID
	if err := audit.Record(ctx, b.pool, audit.Entry{
		ActorID: &id, Action: audit.AdminBackupDownload, ObjectType: "backup", ObjectID: run.ID.String(),
		Details: map[string]any{"runId": run.ID.String(), "name": run.Name},
	}); err != nil {
		_ = r.Close()
		return nil, httpx.Err(err)
	}
	return &huma.StreamResponse{Body: func(c huma.Context) {
		defer func() { _ = r.Close() }()
		c.SetHeader("Content-Type", "application/octet-stream")
		c.SetHeader("Content-Disposition", `attachment; filename="`+run.Name+`"`)
		c.SetHeader("Content-Length", strconv.FormatInt(size, 10))
		c.SetHeader("Cache-Control", "no-store")
		if _, err := io.Copy(c.BodyWriter(), r); err != nil {
			b.log.Warn("backup download interrupted", "run", run.ID, "err", err)
		}
	}}, nil
}

type backupTargetOutput struct{ Body backupops.BackupTarget }

type createTargetInput struct {
	Body destinations.BackupTargetInput
}

func (b *Backups) createTarget(ctx context.Context, in *createTargetInput, actor auth.Actor) (*backupTargetOutput, error) {
	// M5-S11: changing where backups go needs a recent sign-in.
	if err := auth.RequireRecent(actor); err != nil {
		return nil, httpx.Err(err)
	}
	t, err := b.sched.CreateTarget(ctx, actor.UserID, in.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &backupTargetOutput{Body: t}, nil
}

type targetPathInput struct {
	TargetID uuid.UUID `path:"targetId"`
}

type updateTargetInput struct {
	TargetID uuid.UUID `path:"targetId"`
	Body     destinations.BackupTargetInput
}

func (b *Backups) updateTarget(ctx context.Context, in *updateTargetInput, actor auth.Actor) (*backupTargetOutput, error) {
	// M5-S11: changing where backups go needs a recent sign-in.
	if err := auth.RequireRecent(actor); err != nil {
		return nil, httpx.Err(err)
	}
	t, err := b.sched.UpdateTarget(ctx, actor.UserID, in.TargetID, in.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &backupTargetOutput{Body: t}, nil
}

func (b *Backups) deleteTarget(ctx context.Context, in *targetPathInput, actor auth.Actor) (*httpx.NoContent, error) {
	// M5-S11: changing where backups go needs a recent sign-in.
	if err := auth.RequireRecent(actor); err != nil {
		return nil, httpx.Err(err)
	}
	if err := b.sched.DeleteTarget(ctx, actor.UserID, in.TargetID); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

type testTargetInput struct{ Body destinations.TargetTestInput }

type testTargetOutput struct{ Body destinations.TargetTestResult }

func (b *Backups) testTarget(ctx context.Context, in *testTargetInput, actor auth.Actor) (*testTargetOutput, error) {
	// M5-S11: changing where backups go needs a recent sign-in.
	if err := auth.RequireRecent(actor); err != nil {
		return nil, httpx.Err(err)
	}
	r, err := b.sched.Destinations().TestTarget(ctx, actor.UserID, in.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &testTargetOutput{Body: r}, nil
}

// changesTarget reports whether an update moves the archives or changes who
// can read them: the target, its address, a credential or passphrase, or the
// encryption.
func changesTarget(cur backupops.BackupSettings, u backupops.BackupSettingsUpdate) bool {
	trim := strings.TrimSpace
	return u.Target != cur.Target ||
		trim(u.LocalDir) != cur.LocalDir ||
		trim(u.S3Bucket) != cur.S3Bucket ||
		trim(u.S3Endpoint) != cur.S3Endpoint ||
		trim(u.S3Region) != cur.S3Region ||
		strings.Trim(trim(u.S3Prefix), "/") != cur.S3Prefix ||
		u.Encryption != cur.Encryption ||
		u.S3AccessKeyID != nil || u.S3SecretAccessKey != nil || u.Passphrase != nil
}
