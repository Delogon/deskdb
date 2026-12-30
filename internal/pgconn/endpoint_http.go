package pgconn

// PC06: what the web app shows about the network endpoint, and the download of
// its CA certificate (docs/POSTGRES.md).

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"os"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// errNoCA answers while DeskDB has no CA certificate to give out: it made
// none (no endpoint, an external server, or a certificate of the operator's).
const errNoCA = "DeskDB has no CA certificate to offer. It makes one only when it runs the PostgreSQL endpoint with its own certificate; otherwise ask your administrator for the CA of the server's certificate."

type caOutput struct {
	ContentType        string `header:"Content-Type"`
	ContentDisposition string `header:"Content-Disposition"`
	CacheControl       string `header:"Cache-Control"`
	Body               []byte
}

// registerCA mounts the download. It is for people, not for tokens.
func (r *Reads) registerCA(srv *httpx.Server) {
	op := httpx.SessionOperation(http.MethodGet, httpx.APIPrefix+"/postgres/ca", "getPostgresCA",
		"Download the CA certificate of the PostgreSQL port, for sslmode=verify-full. For members of a workspace and instance admins")
	op.Tags = []string{"PostgreSQL connections"}
	op.Errors = append(op.Errors, http.StatusNotFound)
	httpx.Register(srv, op, auth.SessionOnly(r.ca))
}

func (r *Reads) ca(ctx context.Context, _ *auth.Empty, actor auth.Actor) (*caOutput, error) {
	if !actor.IsAdmin {
		var roles []string
		if err := r.pool.QueryRow(ctx, `SELECT COALESCE(array_agg(DISTINCT role), '{}') FROM deskdb.memberships WHERE user_id = $1`,
			actor.UserID).Scan(&roles); err != nil {
			return nil, httpx.Err(fmt.Errorf("pgconn: read the memberships: %w", err))
		}
		may := false
		for _, role := range roles {
			may = may || authz.Can(authz.Role(role), authz.ActionPgConnect)
		}
		if !may {
			return nil, httpx.Err(kernel.Forbidden("Only members of a workspace can download this certificate."))
		}
	}
	cert, err := caCertificate(r.CAFile)
	if err != nil {
		r.log.Warn("could not read the CA certificate of the PostgreSQL port", "err", err)
	}
	if cert == nil {
		return nil, huma.Error404NotFound(errNoCA)
	}
	return &caOutput{
		ContentType: "application/x-pem-file", ContentDisposition: `attachment; filename="deskdb-ca.crt"`,
		CacheControl: "no-store", Body: cert,
	}, nil
}

// caCertificate reads the certificates of a PEM file, and nothing else of it:
// a key that someone put in the same file is never served. Without a path or a
// file it gives nil.
func caCertificate(path string) ([]byte, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []byte
	for block, rest := pem.Decode(data); block != nil; block, rest = pem.Decode(rest) {
		if block.Type == "CERTIFICATE" {
			out = append(out, pem.EncodeToMemory(&pem.Block{Type: block.Type, Bytes: block.Bytes})...)
		}
	}
	return out, nil
}

// endpoint is what the admin page shows about the network endpoint.
func (a *AppDatabases) endpoint(ctx context.Context) (api.PostgresEndpoint, error) {
	out := api.PostgresEndpoint{PortPublished: a.PortPublished}
	set := a.s.Logins.settings
	var err error
	if out.Enabled, err = set.Bool(ctx, KeyEnabled); err != nil {
		return out, err
	}
	if out.Host, err = set.String(ctx, KeyPublicHost); err != nil {
		return out, err
	}
	port, err := set.Int(ctx, KeyPublicPort)
	if err != nil {
		return out, err
	}
	out.Port = int(port)
	if out.SSLMode, err = set.String(ctx, KeySSLModeHint); err != nil {
		return out, err
	}
	if err := a.s.pool.QueryRow(ctx, `SELECT current_setting('ssl') = 'on', current_setting('ssl_min_protocol_version')`).
		Scan(&out.TLS, &out.TLSMinVersion); err != nil {
		return out, fmt.Errorf("pgconn: read the TLS settings: %w", err)
	}
	cert, err := caCertificate(a.CAFile)
	if err != nil {
		a.log.Warn("could not read the CA certificate of the PostgreSQL port", "err", err)
	}
	out.CAAvailable = cert != nil
	if err := a.s.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.pg_logins WHERE state IN ('pending', 'active')`).
		Scan(&out.Logins); err != nil {
		return out, fmt.Errorf("pgconn: count the logins: %w", err)
	}
	return out, nil
}
