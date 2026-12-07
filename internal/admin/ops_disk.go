package admin

// The disk-full guard in the admin panel and on the control socket (M5-S08,
// docs/OPERATIONS.md "Disk full"): the state of the volumes, the ballast, and
// the explicit action that releases it.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/admin/adminroute"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/diskguard"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// DiskStatus is the Disk section.
type DiskStatus struct {
	diskguard.Status
	// RecoveryCommand is the command that releases the ballast on the
	// server, for when the web app cannot be reached.
	RecoveryCommand string `json:"recoveryCommand"`
}

// BallastRelease is what releasing the ballast did.
type BallastRelease struct {
	diskguard.ReleaseResult
	Status DiskStatus `json:"status"`
}

type diskOutput struct{ Body DiskStatus }

type ballastReleaseOutput struct{ Body BallastRelease }

func (o *Ops) diskStatus() DiskStatus {
	return DiskStatus{Status: o.disk.Status(), RecoveryCommand: "deskdb ballast release"}
}

func (o *Ops) registerDisk(srv *httpx.Server) {
	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/disk", "getAdminDisk",
			"Free space on the data, attachment and database volumes, the warning and critical lines, whether the instance is read-only, and the ballast file"),
		adminroute.Guard(o.getDisk))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPost, adminroute.Path+"/ballast/release", "releaseAdminBallast",
			"Delete the ballast file to give a full disk room to breathe. Works in read-only mode. The guard makes the ballast again once free space is above the warning line."),
		adminroute.Guard(o.releaseBallast))
}

func (o *Ops) getDisk(context.Context, *auth.Empty, auth.Actor) (*diskOutput, error) {
	return &diskOutput{Body: o.diskStatus()}, nil
}

func (o *Ops) releaseBallast(ctx context.Context, _ *auth.Empty, actor auth.Actor) (*ballastReleaseOutput, error) {
	id := actor.UserID
	res, err := o.doRelease(ctx, &id, "admin")
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &ballastReleaseOutput{Body: res}, nil
}

// doRelease releases the ballast and records it. The record is written after
// the release and a failure to write it is logged, not returned: on a full
// disk the audit write may be the very thing that fails, and the release
// must not be undone by it.
func (o *Ops) doRelease(ctx context.Context, actor *uuid.UUID, via string) (BallastRelease, error) {
	res, status, err := o.disk.ReleaseBallast(ctx)
	if errors.Is(err, diskguard.ErrDisabled) {
		return BallastRelease{}, errNoGuard
	}
	if err != nil {
		return BallastRelease{}, err
	}
	if res.Released {
		if err := audit.Record(ctx, o.pool, audit.Entry{
			ActorID: actor, Action: audit.AdminBallastRelease, ObjectType: "ballast", ObjectID: "ballast",
			Details: map[string]any{"freedBytes": res.FreedBytes, "via": via},
		}); err != nil {
			o.log().Error("the ballast release could not be recorded in the audit log", "err", err)
		}
	}
	return BallastRelease{ReleaseResult: res, Status: DiskStatus{Status: status, RecoveryCommand: "deskdb ballast release"}}, nil
}

var errNoGuard = kernel.Conflict("The disk guard is switched off (DESKDB_DISK_GUARD=false).")

// ballastControl adds `deskdb ballast release` and `deskdb ballast status` to
// the control socket.
func (o *Ops) ballastControl(mux *http.ServeMux) {
	reply := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /ballast", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusOK, o.diskStatus())
	})
	mux.HandleFunc("POST /ballast/release", func(w http.ResponseWriter, r *http.Request) {
		res, err := o.doRelease(r.Context(), nil, "cli")
		if err != nil {
			status := http.StatusInternalServerError
			msg := "the ballast could not be released; see the server log"
			if errors.Is(err, errNoGuard) {
				status, msg = http.StatusConflict, "the disk guard is switched off (DESKDB_DISK_GUARD=false)"
			}
			reply(w, status, map[string]string{"error": msg})
			return
		}
		reply(w, http.StatusOK, res)
	})
}

func (o *Ops) log() *slog.Logger { return slog.Default() }
