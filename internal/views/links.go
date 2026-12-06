package views

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/csp"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
)

type publishLinkInput struct {
	ViewID uuid.UUID `path:"viewId"`
	Body   struct {
		Password     string   `json:"password,omitempty" maxLength:"72"`
		EmbedOrigins []string `json:"embedOrigins,omitempty" maxItems:"20"`
	}
}
type publishLinkOutput struct {
	Body struct {
		Path string `json:"path"`
	}
}

func (s *Service) registerLinks(srv *httpx.Server) {
	httpx.Register(srv, httpx.ProtectedOperation(http.MethodPost, httpx.APIPrefix+"/views/{viewId}/link", "publishViewLink", "Publish a read-only view link"), auth.Protected(s.publishLink))
	op := httpx.ProtectedOperation(http.MethodDelete, httpx.APIPrefix+"/views/{viewId}/link", "revokeViewLink", "Revoke a view link")
	op.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, op, auth.Protected(s.revokeLink))
	srv.Handle("/shared/{token}", http.HandlerFunc(s.publicLink))
}

// canonicalOrigins accepts only explicit HTTP(S) origins, never CSP syntax.
func canonicalOrigins(origins []string) ([]string, error) {
	out := make([]string, 0, len(origins))
	for _, raw := range origins {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.Opaque != "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(u.Host, "*; \t\r\n\\") {
			return nil, kernel.Invalid("Embed origins must be explicit HTTP or HTTPS origins without a path.")
		}
		out = append(out, u.Scheme+"://"+u.Host)
	}
	return out, nil
}

func (s *Service) authorizeLink(ctx context.Context, tx pgx.Tx, actor auth.Actor, id uuid.UUID) (tables.Table, view, error) {
	t, err := s.viewTable(ctx, tx, actor, id, true)
	if err != nil {
		return tables.Table{}, view{}, err
	}
	if err := authz.New(tx).CheckIn(ctx, actor.UserID, t.WorkspaceID, t.BaseID, authz.ActionShareManage); err != nil {
		return tables.Table{}, view{}, err
	}
	v, err := readVisibleView(ctx, tx, actor, id)
	if err != nil {
		return tables.Table{}, view{}, err
	}
	if v.Owner != nil {
		return tables.Table{}, view{}, kernel.NotFound("view")
	}
	return t, v, nil
}

func (s *Service) publishLink(ctx context.Context, input *publishLinkInput, actor auth.Actor) (*publishLinkOutput, error) {
	origins, err := canonicalOrigins(input.Body.EmbedOrigins)
	if err != nil {
		return nil, httpx.Err(err)
	}
	var hash []byte
	if input.Body.Password != "" {
		hash, err = bcrypt.GenerateFromPassword([]byte(input.Body.Password), bcrypt.DefaultCost)
		if err != nil {
			return nil, httpx.Err(kernel.Invalid("Password is too long."))
		}
	}
	var secret [32]byte
	if _, err = rand.Read(secret[:]); err != nil {
		return nil, httpx.Err(err)
	}
	token := base64.RawURLEncoding.EncodeToString(secret[:])
	digest := sha256.Sum256([]byte(token))
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, v, err := s.authorizeLink(ctx, tx, actor, input.ViewID)
		if err != nil {
			return err
		}
		if v.Kind == KindForm {
			return kernel.Invalid("Publish forms using the form link.")
		}
		_, err = tx.Exec(ctx, `INSERT INTO deskdb.view_links (view_id, token_hash, password_hash, embed_origins) VALUES ($1,$2,$3,$4) ON CONFLICT (view_id) DO UPDATE SET token_hash=EXCLUDED.token_hash, password_hash=EXCLUDED.password_hash, embed_origins=EXCLUDED.embed_origins`, input.ViewID, digest[:], hash, origins)
		if err != nil {
			return err
		}
		// Never the link itself or its password: only that they exist.
		return auditView(ctx, tx, actor, t, audit.ShareLinkPublish, v, map[string]any{
			"protected": hash != nil, "embedOrigins": origins,
		})
	})
	if err != nil {
		return nil, httpx.Err(err)
	}
	out := &publishLinkOutput{}
	out.Body.Path = "/shared/" + token
	return out, nil
}

func (s *Service) revokeLink(ctx context.Context, input *viewInput, actor auth.Actor) (*httpx.NoContent, error) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, v, err := s.authorizeLink(ctx, tx, actor, input.ViewID)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM deskdb.view_links WHERE view_id=$1`, input.ViewID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return auditView(ctx, tx, actor, t, audit.ShareLinkRevoke, v, nil)
	})
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

type publicPage struct {
	// Lang and T are the language of the page's own words, chosen from the
	// request's Accept-Language; the view's data stays as stored.
	Lang             string
	T                publicText
	Name             string
	Fields           []string
	Rows             [][]string
	Challenge        bool
	Wrong            bool
	Next             string
	PasswordRequired bool
}

// publicText holds the words the shared page and its errors use.
type publicText struct {
	WrongPassword, EnterPassword, View, Password, NextPage string
	InvalidRequest, TooManyAttempts, LoadFailed            string
}

// publicTexts has one entry per language. English is the fallback; adding a
// language is one more entry (see docs/TRANSLATING.md).
var publicTexts = map[string]publicText{
	"en": {
		WrongPassword: "Incorrect password.", EnterPassword: "Enter the password to view this link.", View: "View",
		Password: "Password", NextPage: "Next page",
		InvalidRequest: "Invalid request", TooManyAttempts: "Too many attempts", LoadFailed: "Unable to load shared view",
	},
	"de": {
		WrongPassword: "Falsches Passwort.", EnterPassword: "Geben Sie das Passwort ein, um diesen Link anzusehen.", View: "Ansehen",
		Password: "Passwort", NextPage: "Nächste Seite",
		InvalidRequest: "Ungültige Anfrage", TooManyAttempts: "Zu viele Versuche", LoadFailed: "Die geteilte Ansicht konnte nicht geladen werden",
	},
}

// publicLanguage picks the page language from Accept-Language: the first
// listed language that has a translation, else English.
func publicLanguage(r *http.Request) (string, publicText) {
	for _, part := range strings.Split(r.Header.Get("Accept-Language"), ",") {
		tag, _, _ := strings.Cut(strings.TrimSpace(part), ";")
		base, _, _ := strings.Cut(strings.ToLower(tag), "-")
		if text, ok := publicTexts[base]; ok {
			return base, text
		}
	}
	return "en", publicTexts["en"]
}

// publicCSS is the page's one stylesheet. The page's policy allows it by hash,
// so it needs no 'unsafe-inline'.
const publicCSS = `body{font:16px system-ui;margin:2rem;color:#222}table{border-collapse:collapse;max-width:100%;display:block;overflow:auto}td,th{border:1px solid #ddd;padding:.5rem;text-align:left}th{background:#f5f5f5}`

// publicPolicy is the page's Content-Security-Policy; ancestors is the
// frame-ancestors list.
func publicPolicy(ancestors string) string {
	return "default-src 'none'; style-src " + csp.StyleHash(publicCSS) + "; form-action 'self'; frame-ancestors " + ancestors + "; report-uri " + csp.ReportPath
}

var publicTemplate = template.Must(template.New("shared").Parse(`<!doctype html><html lang="{{.Lang}}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>{{.Name}}</title><style>` + publicCSS + `</style></head><body><h1>{{.Name}}</h1>{{if .Challenge}}<p>{{if .Wrong}}{{.T.WrongPassword}} {{end}}{{.T.EnterPassword}}</p><form method="post"><input type="password" name="password" required autocomplete="current-password"><button>{{.T.View}}</button></form>{{else}}<table><thead><tr>{{range .Fields}}<th>{{.}}</th>{{end}}</tr></thead><tbody>{{range .Rows}}<tr>{{range .}}<td>{{.}}</td>{{end}}</tr>{{end}}</tbody></table>{{if .Next}}<form method="post"><input type="hidden" name="cursor" value="{{.Next}}">{{if .PasswordRequired}}<label>{{.T.Password}} <input type="password" name="password" required autocomplete="current-password"></label>{{end}}<button>{{.T.NextPage}}</button></form>{{end}}{{end}}</body></html>`))

func (s *Service) publicLink(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", publicPolicy("'none'"))
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	token := r.PathValue("token")
	if len(token) != 43 {
		http.NotFound(w, r)
		return
	}
	digest := sha256.Sum256([]byte(token))
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if err := r.ParseForm(); err != nil {
			http.Error(w, publicTexts[firstLang(r)].InvalidRequest, http.StatusBadRequest)
			return
		}
	}
	lang, text := publicLanguage(r)
	page := publicPage{Lang: lang, T: text}
	var origins []string
	err := pgx.BeginFunc(r.Context(), s.pool, func(tx pgx.Tx) error {
		var v view
		var password []byte
		err := tx.QueryRow(r.Context(), `SELECT v.id,v.table_id,v.name,v.kind,v.owner_user_id,v.locked,v.config,l.password_hash,l.embed_origins FROM deskdb.view_links l JOIN deskdb.views v ON v.id=l.view_id WHERE l.token_hash=$1 AND v.deleted_at IS NULL AND v.owner_user_id IS NULL AND v.kind <> 'form' FOR SHARE OF l,v`, digest[:]).Scan(&v.ID, &v.TableID, &v.Name, &v.Kind, &v.Owner, &v.Locked, &v.Config, &password, &origins)
		if err != nil {
			return err
		}
		page.Name = v.Name
		page.PasswordRequired = len(password) > 0
		if page.PasswordRequired && r.Method == http.MethodPost {
			ip := "unknown"
			if info := httpx.Info(r); info != nil {
				ip = info.ClientIP
			}
			if ok, _ := s.linkAttempts.Allow(ip + ":" + token); !ok {
				return kernel.TooMany(0)
			}
		}
		if page.PasswordRequired && (r.Method != http.MethodPost || bcrypt.CompareHashAndPassword(password, []byte(r.FormValue("password"))) != nil) {
			page.Challenge = true
			page.Wrong = r.Method == http.MethodPost
			return nil
		}
		full, err := s.tables.LoadWithSchemaLock(r.Context(), tx, v.TableID)
		if err != nil {
			return err
		}
		// A visitor sees what the Viewer role sees (docs/PERMISSIONS.md):
		// a table hidden from viewers is not shared, and a hidden field is
		// neither shown nor sorted by. The view's own filter still applies
		// to every field, so the link never shows more records than it did.
		public, err := s.tables.PublicAccess(r.Context(), tx, full.BaseID)
		if err != nil {
			return err
		}
		if !public.TableVisible(full.ID) {
			return kernel.NotFound("view")
		}
		t := public.Narrow(full)
		var cfg gridConfig
		if err = kernel.Unmarshal(v.Config, &cfg); err != nil {
			return err
		}
		if v.Kind == KindChart {
			// M7-D10: a chart is shown as the table of its numbers, from the
			// same checked aggregate path as the app, for what the Viewer sees.
			if cfg.Chart == nil {
				return kernel.NotFound("view")
			}
			page.Fields, page.Rows, err = s.sharedChart(r.Context(), tx, full, t, *cfg.Chart, cfg.Filter, cfg.Search)
			return err
		}
		hidden := map[string]bool{}
		for _, id := range cfg.Columns.Hidden {
			hidden[id] = true
		}
		byID := map[string]int{}
		for i, f := range t.Fields {
			byID[f.ID.String()] = i
		}
		ordered := make([]int, 0, len(t.Fields))
		seen := map[int]bool{}
		for _, id := range cfg.Columns.Order {
			if i, ok := byID[id]; ok && !seen[i] {
				ordered = append(ordered, i)
				seen[i] = true
			}
		}
		for i := range t.Fields {
			if !seen[i] {
				ordered = append(ordered, i)
			}
		}
		q := records.Query{Filter: cfg.Filter, Search: cfg.Search, Cursor: r.FormValue("cursor")}
		for _, i := range ordered {
			f := t.Fields[i]
			if !hidden[f.ID.String()] {
				page.Fields = append(page.Fields, f.Name)
				q.FieldIDs = append(q.FieldIDs, f.ID)
			}
		}
		for _, sort := range cfg.Sorts {
			if id, err := uuid.Parse(sort.FieldID); err == nil {
				q.Sorts = append(q.Sorts, api.Sort{FieldID: id, Direction: sort.Direction})
			}
		}
		q.Sorts = records.VisibleSorts(t, q.Sorts)
		result, err := s.query.QueryShared(r.Context(), tx, full, q)
		if err != nil {
			return err
		}
		for _, row := range result.Records {
			cells := make([]string, 0, len(q.FieldIDs))
			for _, id := range q.FieldIDs {
				value := row.Values[id.String()]
				if value == nil {
					cells = append(cells, "")
				} else {
					cells = append(cells, fmt.Sprint(value))
				}
			}
			page.Rows = append(page.Rows, cells)
		}
		page.Next = result.NextCursor
		return nil
	})
	if err != nil {
		var limited *kernel.TooManyError
		if errors.As(err, &limited) {
			http.Error(w, text.TooManyAttempts, http.StatusTooManyRequests)
			return
		}
		if errors.Is(err, pgx.ErrNoRows) || kernel.AsNotFound(err) {
			http.NotFound(w, r)
		} else {
			http.Error(w, text.LoadFailed, http.StatusInternalServerError)
		}
		return
	}
	if len(origins) > 0 {
		w.Header().Del("X-Frame-Options")
		w.Header().Set("Content-Security-Policy", publicPolicy(strings.Join(origins, " ")))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if page.Wrong {
		w.WriteHeader(http.StatusUnauthorized)
	}
	_ = publicTemplate.Execute(w, page)
}

func firstLang(r *http.Request) string {
	lang, _ := publicLanguage(r)
	return lang
}
