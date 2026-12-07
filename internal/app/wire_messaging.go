package app

import (
	"github.com/Delogon/deskdb/internal/automations"
	"github.com/Delogon/deskdb/internal/comments"
	"github.com/Delogon/deskdb/internal/invites"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/notifications"
	"github.com/Delogon/deskdb/internal/permissions"
	"github.com/Delogon/deskdb/internal/tlsseen"
	"github.com/Delogon/deskdb/internal/webhooks"
)

// wireMessaging builds the job queue, mail and notifications. Modules register
// their job kinds and schedules on the queue while the app is built, before
// Start.
func (a *App) wireMessaging(opts Options, module moduleLogger) error {
	var err error
	workers := opts.Cfg.Limits.JobWorkers
	if opts.Process == ProcessMaintain { // M5 review S1
		workers = maintainWorkers
	}
	a.Jobs = jobs.New(opts.Pool, jobs.Options{
		Workers:  workers,
		Log:      module("jobs"),
		Observer: a.Metrics.ObserveJob,
	})
	a.Mail, err = mail.New(opts.Cfg, a.Jobs, module("mail"), mail.Options{Observer: a.Metrics.ObserveMail, Secrets: opts.Secrets})
	if err != nil {
		return err
	}
	a.Notifications, err = notifications.New(opts.Pool, a.Jobs, a.Mail, module("notifications"), notifications.Options{})
	if err != nil {
		return err
	}
	return nil
}

// wireIntegrations builds what talks to the outside or reacts to changes:
// automations, webhooks, invitations and comments.
func (a *App) wireIntegrations(opts Options, module moduleLogger) error {
	var err error
	a.Automations, err = automations.New(opts.Pool, a.Authz, a.Bases, a.Tables, a.Records, a.Views, a.Jobs,
		automations.Options{
			Log: module("automations"), ChainBudget: opts.Cfg.Automations.ChainBudget, EmailHourly: opts.Cfg.Automations.EmailHourly,
		})
	if err != nil {
		return err
	}
	a.Records.SetWriteHook(a.Automations.OnRecordWrites)
	a.Records.SetWriteWatch(a.Automations.WatchesTable)
	// E-mail, URL and notify actions, the webhook trigger and failure
	// alerts .
	a.Automations.Connect(automations.Outside{
		Mail: a.Mail, Notifications: a.Notifications, Outbound: a.Outbound.ForClass(tlsseen.ClassAutomation), Secrets: a.Secrets,
		PublicOrigin: opts.Cfg.PublicOrigin,
	})
	a.Webhooks, err = webhooks.New(webhooks.Options{
		Pool: opts.Pool, Authz: a.Authz, Bases: a.Bases, Tables: a.Tables, Records: a.Records,
		Jobs: a.Jobs, Mail: a.Mail, Outbound: a.Outbound.ForClass(tlsseen.ClassWebhook), Secrets: a.Secrets, Log: module("webhooks"),
	})
	if err != nil {
		return err
	}
	a.Invites, err = invites.New(opts.Cfg, opts.Pool, a.Authz, a.Auth, a.Mail, a.Jobs)
	if err != nil {
		return err
	}
	a.Comments = comments.New(comments.Options{
		Pool: opts.Pool, Authz: a.Authz, Tables: a.Tables, Records: a.Records,
		Files: a.Attachments, Notifications: a.Notifications, Log: module("comments"),
	})
	// Hidden tables and their records are not told about (#47), nor are
	// deleted comments or comments on records in the trash (#55).
	a.Notifications.SetVisibility(comments.NotificationVisibility{
		Base: permissions.NotificationVisibility{Base: notifications.WorkspaceVisibility(), Tables: a.Tables},
	})
	if !opts.Cfg.SMTP.Configured() && opts.Process != ProcessMaintain { // maintain sends no mail itself
		opts.Log.Warn("no SMTP server is configured; email is recorded as skipped instead of sent. Set DESKDB_SMTP_HOST, or fill in the e-mail section of the admin panel, to send it.")
	}

	return nil
}
