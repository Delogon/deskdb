// Package admin is the instance administration API behind the admin panel
// (web/src/pages/admin): settings, users, workspaces and quotas. docs/ADMIN.md
// describes what an instance admin can do.
//
// Who may use it is decided in one place, adminroute.Guard, for every route under
// /api/v1/admin: an instance admin (users.is_admin) signed in with a session.
// Everybody else, including an admin's API token, is told the route does not
// exist (404, not 403), before the request is even read. Anonymous callers
// get the usual 401.
//
// Later admin features (backups, operations, the scorecard) add their routes
// with Register in their own package and use adminroute's Guard, so the one
// check stays the one check.
package admin

import (
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/quota"
	"github.com/Delogon/deskdb/internal/settings"
)

// Service implements the admin API.
type Service struct {
	pool     *pgxpool.Pool
	auth     *auth.Service
	settings *settings.Store
	quota    *quota.Service
	mail     *mail.Service
}

// Options are what New needs.
type Options struct {
	Pool     *pgxpool.Pool
	Auth     *auth.Service
	Settings *settings.Store
	Quota    *quota.Service
	Mail     *mail.Service
}

// New creates the service.
func New(o Options) *Service {
	return &Service{pool: o.Pool, auth: o.Auth, settings: o.Settings, quota: o.Quota, mail: o.Mail}
}
