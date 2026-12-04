package views

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type publishFormInput struct {
	ViewID uuid.UUID `path:"viewId"`
	Body   struct {
		RequireSignIn bool `json:"requireSignIn,omitempty"`
		ResponseCap   *int `json:"responseCap,omitempty" minimum:"1" maximum:"2147483647"`
	}
}
type publicFormInput struct {
	Token string `path:"token"`
}
type publicFormOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         FormContract
}
type submitFormInput struct {
	Token string `path:"token"`
	Body  struct {
		Values map[string]any `json:"values"`
	}
}

func (s *Service) registerForms(srv *httpx.Server) {
	httpx.Register(srv, httpx.ProtectedOperation(http.MethodPost, httpx.APIPrefix+"/views/{viewId}/form-link", "publishForm", "Publish a form"), auth.Protected(s.publishForm))
	op := httpx.ProtectedOperation(http.MethodDelete, httpx.APIPrefix+"/views/{viewId}/form-link", "revokeForm", "Revoke a published form")
	op.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, op, auth.Protected(s.revokeForm))
	httpx.Register(srv, httpx.Operation(http.MethodGet, httpx.APIPrefix+"/forms/{token}", "getPublishedForm", "Get a published form"), s.getPublishedForm)
	submit := httpx.Operation(http.MethodPost, httpx.APIPrefix+"/forms/{token}/responses", "submitPublishedForm", "Submit a published form")
	submit.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, submit, s.submitPublishedForm)
}
func (s *Service) publishForm(ctx context.Context, in *publishFormInput, actor auth.Actor) (*publishLinkOutput, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return nil, httpx.Err(err)
	}
	token := base64.RawURLEncoding.EncodeToString(secret[:])
	digest := sha256.Sum256([]byte(token))
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, v, err := s.authorizeLink(ctx, tx, actor, in.ViewID)
		if err != nil {
			return err
		}
		if v.Kind != KindForm {
			return kernel.NotFound("form")
		}
		_, err = tx.Exec(ctx, `INSERT INTO deskdb.form_links(view_id,token_hash,require_sign_in,response_cap) VALUES($1,$2,$3,$4) ON CONFLICT(view_id) DO UPDATE SET token_hash=excluded.token_hash, require_sign_in=excluded.require_sign_in, response_cap=excluded.response_cap, response_count=0`, in.ViewID, digest[:], in.Body.RequireSignIn, in.Body.ResponseCap)
		if err != nil {
			return err
		}
		return auditView(ctx, tx, actor, t, audit.FormPublish, v, map[string]any{
			"requireSignIn": in.Body.RequireSignIn, "responseCap": in.Body.ResponseCap,
		})
	})
	if err != nil {
		return nil, httpx.Err(err)
	}
	out := &publishLinkOutput{}
	out.Body.Path = "/forms/" + token
	return out, nil
}
func (s *Service) revokeForm(ctx context.Context, in *viewInput, actor auth.Actor) (*httpx.NoContent, error) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, v, err := s.authorizeLink(ctx, tx, actor, in.ViewID)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM deskdb.form_links WHERE view_id=$1`, in.ViewID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return auditView(ctx, tx, actor, t, audit.FormRevoke, v, nil)
	})
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}
func formDigest(token string) ([]byte, error) {
	if len(token) != 43 {
		return nil, kernel.NotFound("form")
	}
	digest := sha256.Sum256([]byte(token))
	return digest[:], nil
}
func (s *Service) getPublishedForm(ctx context.Context, in *publicFormInput) (*publicFormOutput, error) {
	digest, err := formDigest(in.Token)
	if err != nil {
		return nil, httpx.Err(err)
	}
	var contract FormContract
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var v view
		var signIn bool
		err := tx.QueryRow(ctx, `SELECT v.id,v.table_id,v.name,v.kind,v.owner_user_id,v.locked,v.config,l.require_sign_in FROM deskdb.form_links l JOIN deskdb.views v ON v.id=l.view_id WHERE l.token_hash=$1 AND v.kind='form' AND v.deleted_at IS NULL AND v.owner_user_id IS NULL AND (l.response_cap IS NULL OR l.response_count < l.response_cap) FOR SHARE OF l,v`, digest).Scan(&v.ID, &v.TableID, &v.Name, &v.Kind, &v.Owner, &v.Locked, &v.Config, &signIn)
		if err == pgx.ErrNoRows {
			return kernel.NotFound("form")
		}
		if err != nil {
			return err
		}
		if _, ok := auth.ActorFrom(ctx); signIn && !ok {
			return kernel.Unauthorized()
		}
		t, err := s.tables.LoadWithSchemaLock(ctx, tx, v.TableID)
		if err != nil {
			return err
		}
		// A respondent sees what the Viewer role sees (docs/PERMISSIONS.md).
		if t, err = s.tables.Public(ctx, tx, t); err != nil {
			return err
		}
		contract, err = s.BuildFormContract(v.ID, v.Name, t, v.Config)
		return err
	})
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &publicFormOutput{CacheControl: "no-store", Body: contract}, nil
}
func (s *Service) submitPublishedForm(ctx context.Context, in *submitFormInput) (*httpx.NoContent, error) {
	digest, err := formDigest(in.Token)
	if err != nil {
		return nil, httpx.Err(err)
	}
	actor, _ := auth.ActorFrom(ctx)
	if err = s.query.SubmitPublished(ctx, actor, digest, in.Body.Values); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}
