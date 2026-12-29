package pgconn

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/settings"
)

// The job kinds. Only the maintenance process claims them
// (app.MaintenanceKinds).
const (
	KindApply = "pgconn.apply"
	KindCheck = "pgconn.check"
)

const (
	checkSchedule = "pgconn-check"
	checkSpec     = "@every 5m"
)

// Options are what New needs.
type Options struct {
	// Pool is the process's own pool: deskdb_app in the server, the owner role
	// in the maintenance process.
	Pool     *pgxpool.Pool
	Queue    *jobs.Queue
	Settings *settings.Store
	Alerts   alerts.Raiser
	Profile  kernel.Profile
	Log      *slog.Logger
}

// Service is the package wired into a process.
type Service struct {
	Logins  *Logins
	Manager *Manager

	pool  *pgxpool.Pool
	check jobs.Kind[struct{}]
}

// New declares the settings and registers the jobs, so call it before the
// queue starts.
func New(o Options) (*Service, error) {
	if o.Pool == nil || o.Queue == nil || o.Settings == nil {
		return nil, errors.New("pgconn: a pool, a queue and the settings are required")
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	DefineSettings(o.Settings, o.Profile)
	m := &Manager{pool: o.Pool, profile: o.Profile, alerts: o.Alerts, log: o.Log, provisioners: map[Kind]Provisioner{}}
	// Both kinds take access away as well as give it, so they go on while the
	// disk guard has the instance read-only. Nothing new is asked for then.
	m.apply = jobs.Register(o.Queue, KindApply, jobs.KindOptions{
		MaxAttempts: 6, Timeout: 10 * time.Minute, Backoff: 5 * time.Second, MaxBackoff: 5 * time.Minute,
		Priority: 10, MaxConcurrent: 1, ReadOnly: jobs.ReadOnlyKeep,
	}, m.runApply)
	check := jobs.Register(o.Queue, KindCheck, jobs.KindOptions{
		MaxAttempts: 1, Timeout: 5 * time.Minute, MaxConcurrent: 1, ReadOnly: jobs.ReadOnlyKeep,
	}, m.runCheck)
	if err := check.Every(checkSchedule, checkSpec, struct{}{}); err != nil {
		return nil, err
	}
	return &Service{
		Logins:  &Logins{pool: o.Pool, settings: o.Settings, log: o.Log, apply: m.apply},
		Manager: m, pool: o.Pool, check: check,
	}, nil
}

// RegisterProvisioner sets what builds the logins of one kind. Call it once
// per kind, before the queue starts. It panics on a second one, a
// programming error.
func (s *Service) RegisterProvisioner(kind Kind, p Provisioner) {
	if _, dup := s.Manager.provisioners[kind]; dup || p == nil {
		panic("pgconn: provisioner for " + string(kind) + " registered twice, or nil")
	}
	s.Manager.provisioners[kind] = p
}

// ReplaceProvisioner is for tests that need a provisioner of their own.
func (s *Service) ReplaceProvisioner(kind Kind, p Provisioner) { s.Manager.provisioners[kind] = p }

// StartCheck queues a check now, for the start of the maintenance process.
func (s *Service) StartCheck(ctx context.Context) error {
	_, err := s.check.Enqueue(ctx, s.pool, struct{}{})
	return err
}

const notManager = "this process's database role may not create roles"

func (m *Manager) runApply(ctx context.Context, job jobs.Job[applyArgs]) error {
	err := m.Apply(ctx, job.Args.LoginID)
	if errors.Is(err, ErrNotManager) {
		if _, rerr := readLogin(ctx, m.pool, job.Args.LoginID, ""); kernel.AsNotFound(rerr) {
			return jobs.Skip(notManager)
		}
	}
	// A shutdown hands the job back; it is no failure. Running out of time is.
	if err != nil && !errors.Is(ctx.Err(), context.Canceled) {
		m.fail(ctx, job.Args.LoginID, err, job.Attempt >= job.MaxAttempts || jobs.IsPermanent(err))
	}
	return err
}

func (m *Manager) runCheck(ctx context.Context, _ jobs.Job[struct{}]) error {
	rep, err := m.Check(ctx)
	if errors.Is(err, ErrNotManager) {
		return jobs.Skip(notManager)
	}
	for _, f := range rep.Findings {
		m.log.Warn("pgconn: a login does not match its design", "role", f.Role, "check", f.Check, "detail", f.Detail, "off", f.Off)
	}
	return err
}
