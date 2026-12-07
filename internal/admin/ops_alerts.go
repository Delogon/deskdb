package admin

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/admin/adminroute"
	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// historyLimit is how many cleared alerts the Alerts section lists.
const historyLimit = 50

// AlertView is an alert written in the language the request asked for.
type AlertView struct {
	ID             uuid.UUID       `json:"id"`
	Key            string          `json:"key" doc:"The stable name of the alert, such as backup.failed."`
	Severity       alerts.Severity `json:"severity" enum:"info,warning,critical"`
	Title          string          `json:"title"`
	Message        string          `json:"message" doc:"The details, one line per line."`
	Args           map[string]any  `json:"args"`
	Path           string          `json:"path,omitempty" doc:"The page of the app that helps, such as /admin/backups."`
	FirstSeenAt    time.Time       `json:"firstSeenAt"`
	LastSeenAt     time.Time       `json:"lastSeenAt"`
	AcknowledgedAt *time.Time      `json:"acknowledgedAt,omitempty"`
	AcknowledgedBy *uuid.UUID      `json:"acknowledgedBy,omitempty"`
	ClearedAt      *time.Time      `json:"clearedAt,omitempty"`
}

// AlertOverview is the open alerts and the latest cleared ones.
type AlertOverview struct {
	Open    []AlertView `json:"open"`
	History []AlertView `json:"history"`
}

func viewOf(a alerts.Alert, lang string) AlertView {
	m := alerts.Describe(a.Key, lang, a.Args)
	return AlertView{
		ID: a.ID, Key: a.Key, Severity: a.Severity, Title: m.Title, Message: m.Body, Args: a.Args, Path: m.Path,
		FirstSeenAt: a.FirstSeenAt, LastSeenAt: a.LastSeenAt,
		AcknowledgedAt: a.AcknowledgedAt, AcknowledgedBy: a.AcknowledgedBy, ClearedAt: a.ClearedAt,
	}
}

type alertLang struct {
	AcceptLanguage string `header:"Accept-Language"`
}

type alertsOutput struct{ Body AlertOverview }

type alertOutput struct{ Body AlertView }

type acknowledgeInput struct {
	alertLang
	AlertID uuid.UUID `path:"alertId"`
}

type channelsOutput struct{ Body alerts.ChannelSettings }

// ChannelsSaved is the new settings and, once, a newly made signing secret.
type ChannelsSaved struct {
	Settings alerts.ChannelSettings `json:"settings"`
	// WebhookSecret is the signing secret of the webhook, only in the answer
	// that made it. Keep it: it is never shown again.
	WebhookSecret string `json:"webhookSecret,omitempty"`
}

type channelsSavedOutput struct{ Body ChannelsSaved }

type updateChannelsInput struct{ Body alerts.ChannelUpdate }

// ChannelTest is what came of the test of each channel that is set up.
type ChannelTest struct {
	Results []alerts.ChannelTestResult `json:"results"`
}

type channelTestOutput struct{ Body ChannelTest }

func (o *Ops) registerAlerts(srv *httpx.Server) {
	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/alerts", "listAdminAlerts",
			"The open instance alerts and the latest cleared ones, written in the language of Accept-Language"),
		adminroute.Guard(o.listAlerts))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPost, adminroute.Path+"/alerts/{alertId}/acknowledge", "acknowledgeAdminAlert",
			"Mark an open alert as seen: it leaves the banner and stops notifying, and stays open until its cause is gone"),
		adminroute.Guard(o.acknowledgeAlert))
	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/alerts/channels", "getAdminAlertChannels",
			"Where alerts are sent besides the app: e-mail, a signed webhook, an ntfy push URL and a heartbeat URL. Secrets and URLs are never returned."),
		adminroute.Guard(o.getAlertChannels))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPut, adminroute.Path+"/alerts/channels", "updateAdminAlertChannels",
			"Change the alert channels. Secrets and URLs are stored encrypted; a new webhook signing secret is returned once."),
		adminroute.Guard(o.updateAlertChannels))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPost, adminroute.Path+"/alerts/channels/test", "testAdminAlertChannels",
			"Send a test notification to the webhook and the push URL and ping the heartbeat URL, now"),
		adminroute.Guard(o.testAlertChannels))
}

func (o *Ops) listAlerts(ctx context.Context, in *alertLang, _ auth.Actor) (*alertsOutput, error) {
	out := AlertOverview{Open: []AlertView{}, History: []AlertView{}}
	if o.alerts == nil {
		return &alertsOutput{Body: out}, nil
	}
	lang := kernel.LangFromAccept(in.AcceptLanguage)
	ov, err := o.alerts.List(ctx, historyLimit)
	if err != nil {
		return nil, httpx.Err(err)
	}
	for _, a := range ov.Open {
		out.Open = append(out.Open, viewOf(a, lang))
	}
	for _, a := range ov.History {
		out.History = append(out.History, viewOf(a, lang))
	}
	return &alertsOutput{Body: out}, nil
}

func (o *Ops) acknowledgeAlert(ctx context.Context, in *acknowledgeInput, actor auth.Actor) (*alertOutput, error) {
	a, err := o.alerts.Acknowledge(ctx, in.AlertID, actor.UserID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	id := actor.UserID
	if err := audit.Record(ctx, o.pool, audit.Entry{
		ActorID: &id, Action: audit.AdminAlertAcknowledge, ObjectType: "alert", ObjectID: a.ID.String(),
		Details: map[string]any{"key": a.Key},
	}); err != nil {
		return nil, httpx.Err(err)
	}
	return &alertOutput{Body: viewOf(a, kernel.LangFromAccept(in.AcceptLanguage))}, nil
}

func (o *Ops) getAlertChannels(ctx context.Context, _ *auth.Empty, _ auth.Actor) (*channelsOutput, error) {
	c, err := o.alerts.Channels(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &channelsOutput{Body: c}, nil
}

func (o *Ops) updateAlertChannels(ctx context.Context, in *updateChannelsInput, actor auth.Actor) (*channelsSavedOutput, error) {
	r, err := o.alerts.UpdateChannels(ctx, actor.UserID, in.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &channelsSavedOutput{Body: ChannelsSaved{Settings: r.Settings, WebhookSecret: r.WebhookSecret}}, nil
}

func (o *Ops) testAlertChannels(ctx context.Context, in *alertLang, _ auth.Actor) (*channelTestOutput, error) {
	res, err := o.alerts.TestChannels(ctx, kernel.LangFromAccept(in.AcceptLanguage))
	if err != nil {
		return nil, httpx.Err(err)
	}
	if res == nil {
		res = []alerts.ChannelTestResult{}
	}
	return &channelTestOutput{Body: ChannelTest{Results: res}}, nil
}
