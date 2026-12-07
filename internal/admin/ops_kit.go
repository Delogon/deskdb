package admin

// The recovery kit (M5-S03, docs/admin/backup-checklist.md): the admin panel
// and first-run setup show it until an admin confirms it with the check code;
// afterwards only the local control socket (`deskdb kit show`) shows it again.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/admin/adminroute"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/secrets"
)

// KitStatus says whether the recovery kit was saved. It holds no key material.
type KitStatus struct {
	Available   bool       `json:"available" doc:"False when the server has no secret key, so there is no kit."`
	Confirmed   bool       `json:"confirmed" doc:"Whether an admin typed the check code. Once true, the kit is shown only by the command deskdb kit show on the server."`
	CreatedAt   *time.Time `json:"createdAt,omitempty"`
	ConfirmedAt *time.Time `json:"confirmedAt,omitempty"`
}

// KitMaterial is the kit itself. It is returned only while it is unconfirmed.
type KitMaterial struct {
	Instance    string    `json:"instance"`
	CreatedAt   time.Time `json:"createdAt"`
	SecretKey   string    `json:"secretKey"`
	RecoveryKey string    `json:"recoveryKey"`
	CheckCode   string    `json:"checkCode"`
	Text        string    `json:"text" doc:"The kit as the text file to download."`
}

// KitConfirm is the check code the admin typed.
type KitConfirm struct {
	CheckCode string `json:"checkCode" minLength:"1" maxLength:"40" doc:"The check code printed in the kit, XXXX-XXXX."`
}

type kitStatusOutput struct{ Body KitStatus }
type kitMaterialOutput struct{ Body KitMaterial }
type kitConfirmInput struct{ Body KitConfirm }

func (o *Ops) registerKit(srv *httpx.Server) {
	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/recovery-kit", "getAdminRecoveryKit",
			"Whether the recovery kit was downloaded and confirmed. No key material."),
		adminroute.Guard(o.getKit))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPost, adminroute.Path+"/recovery-kit/show", "showAdminRecoveryKit",
			"Show the recovery kit with its keys. Refused once the kit is confirmed: use `deskdb kit show` on the server."),
		adminroute.Guard(o.showKit))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPost, adminroute.Path+"/recovery-kit/confirm", "confirmAdminRecoveryKit",
			"Confirm that the kit was saved by typing its check code"),
		adminroute.Guard(o.confirmKit))
}

func (o *Ops) kitStatus(ctx context.Context) (KitStatus, error) {
	if o.secrets == nil {
		return KitStatus{}, nil
	}
	if _, err := recovery.Ensure(ctx, o.pool, o.secrets); err != nil {
		return KitStatus{}, err
	}
	st, err := recovery.Status(ctx, o.pool)
	if err != nil {
		return KitStatus{}, err
	}
	return KitStatus{Available: true, Confirmed: st.Confirmed, CreatedAt: &st.Created, ConfirmedAt: st.ConfirmedAt}, nil
}

func (o *Ops) getKit(ctx context.Context, _ *auth.Empty, _ auth.Actor) (*kitStatusOutput, error) {
	st, err := o.kitStatus(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &kitStatusOutput{Body: st}, nil
}

func (o *Ops) kitMaterial(ctx context.Context) (KitMaterial, error) {
	kit, err := recovery.Build(ctx, o.pool, o.secrets, o.cfg.PublicOrigin)
	if err != nil {
		return KitMaterial{}, err
	}
	return KitMaterial{
		Instance: kit.Instance, CreatedAt: kit.Created, SecretKey: kit.SecretKey,
		RecoveryKey: kit.RecoveryKey.String(), CheckCode: kit.CheckCode, Text: kit.Text(),
	}, nil
}

var errNoKeyForKit = kernel.Conflict("The server has no secret key, so there is no recovery kit. Set DESKDB_SECRET_KEY or DESKDB_SECRET_KEY_FILE, or let the server make one in its data directory.")

func (o *Ops) showKit(ctx context.Context, _ *auth.Empty, actor auth.Actor) (*kitMaterialOutput, error) {
	// The kit holds the keys to every archive: a recent sign-in first (M5-S11).
	if err := auth.RequireRecent(actor); err != nil {
		return nil, httpx.Err(err)
	}
	if o.secrets == nil {
		return nil, httpx.Err(errNoKeyForKit)
	}
	st, err := o.kitStatus(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	if st.Confirmed {
		return nil, httpx.Err(kernel.Conflict("The kit was confirmed, so it is no longer shown here. Run `deskdb kit show` on the server to see it again."))
	}
	m, err := o.kitMaterial(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	id := actor.UserID
	if err := recovery.RecordShown(ctx, o.pool, &id, "admin"); err != nil {
		return nil, httpx.Err(err)
	}
	return &kitMaterialOutput{Body: m}, nil
}

func (o *Ops) confirmKit(ctx context.Context, in *kitConfirmInput, actor auth.Actor) (*kitStatusOutput, error) {
	if o.secrets == nil {
		return nil, httpx.Err(errNoKeyForKit)
	}
	if _, err := o.kitStatus(ctx); err != nil {
		return nil, httpx.Err(err)
	}
	err := recovery.Confirm(ctx, o.pool, o.secrets, o.cfg.PublicOrigin, actor.UserID, in.Body.CheckCode)
	if errors.Is(err, recovery.ErrBadCode) {
		return nil, httpx.Err(kernel.Invalid("The check code does not match the kit. Copy it from the kit file exactly."))
	}
	if err != nil {
		return nil, httpx.Err(err)
	}
	st, err := o.kitStatus(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &kitStatusOutput{Body: st}, nil
}

// kitControl adds the kit to the control socket: `deskdb kit show` and
// `deskdb kit rotate`. The socket is the only way to see a confirmed kit.
func (o *Ops) kitControl(mux *http.ServeMux) {
	reply := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	fail := func(w http.ResponseWriter, err error) {
		status := http.StatusInternalServerError
		if errors.Is(err, secrets.ErrNoKey) {
			status = http.StatusConflict
			err = errors.New("the server has no secret key, so there is no recovery kit")
		}
		reply(w, status, map[string]string{"error": errorText(err)})
	}
	mux.HandleFunc("GET /kit", func(w http.ResponseWriter, r *http.Request) {
		if o.secrets == nil {
			fail(w, secrets.ErrNoKey)
			return
		}
		m, err := o.kitMaterial(r.Context())
		if err == nil {
			err = recovery.RecordShown(r.Context(), o.pool, nil, "cli")
		}
		if err != nil {
			fail(w, err)
			return
		}
		st, _ := recovery.Status(r.Context(), o.pool)
		reply(w, http.StatusOK, map[string]any{"kit": m, "confirmed": st.Confirmed})
	})
	mux.HandleFunc("POST /kit/rotate", func(w http.ResponseWriter, r *http.Request) {
		if o.secrets == nil {
			fail(w, secrets.ErrNoKey)
			return
		}
		if _, err := recovery.Rotate(r.Context(), o.pool, o.secrets, uuid.Nil); err != nil {
			fail(w, err)
			return
		}
		m, err := o.kitMaterial(r.Context())
		if err == nil {
			err = recovery.RecordShown(r.Context(), o.pool, nil, "cli")
		}
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, http.StatusOK, map[string]any{"kit": m, "confirmed": false})
	})
}
