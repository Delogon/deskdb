package automations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	netmail "net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/notifications"
	"github.com/Delogon/deskdb/internal/outbound"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/tlsseen"
)

// The trigger and actions that reach outside the base (issue #54). Connect
// registers them.
const (
	TriggerWebhookReceived = "webhook.received"
	ActionEmailSend        = "email.send"
	ActionURLCall          = "url.call"
	ActionUserNotify       = "user.notify"
)

// Limits of the outside actions and the webhook trigger.
const (
	// MaxHookBody is the largest request body a webhook trigger accepts.
	MaxHookBody = 1 << 20
	// hookRequestsPerMinute bounds the requests one webhook URL accepts.
	hookRequestsPerMinute = 120
	// maxRecipients bounds the recipients of one e-mail or notify step,
	// after references were resolved.
	maxRecipients = 50
	// maxResponseKept bounds the part of a url.call response that the run
	// keeps and later steps can read.
	maxResponseKept = 64 << 10
	// maxSubject bounds an e-mail's subject.
	maxSubject = 200
	// maxEmailBody bounds an e-mail's text.
	maxEmailBody = 50_000
	// mailTemplate is the template of an automation's e-mail.
	mailTemplate = "automation"
)

// clearOutside removes the settings of the outside actions from an action of
// another type.
func clearOutside(def *api.AutomationAction) {
	def.To, def.Subject, def.Body, def.URL, def.Method, def.Headers = nil, nil, nil, "", "", nil
}

// clearRecord removes the settings of the record actions.
func clearRecord(def *api.AutomationAction) {
	def.TableID, def.RecordID, def.Values = nil, nil, nil
}

// given reports whether a value is set at all.
func given(v *api.AutomationValue) bool {
	return v != nil && (v.Ref != "" || v.Template != "" || v.Value != nil)
}

// ------------------------------------------------------------- webhook trigger

// webhookTrigger fires when its secret URL receives a request.
type webhookTrigger struct{}

func (webhookTrigger) Validate(_ context.Context, env *Env, def *api.AutomationTrigger) error {
	if env.s.keyring == nil {
		return errNoSecretKey
	}
	def.TableID, def.FieldIDs, def.ViewID, def.Schedule = nil, nil, nil, nil
	return nil
}

func (webhookTrigger) Record(api.AutomationTrigger) (*uuid.UUID, bool) { return nil, false }

// CheckRef offers trigger.body and anything inside it, trigger.query.<name>
// and trigger.contentType.
func (webhookTrigger) CheckRef(_ context.Context, _ *Env, _ api.AutomationTrigger, path []string) (bool, error) {
	switch {
	case len(path) >= 1 && path[0] == "body":
		return true, nil
	case len(path) == 2 && path[0] == "query":
		return true, nil
	case len(path) == 1 && path[0] == "contentType":
		return true, nil
	}
	return false, nil
}

// hookData is the trigger data of a received request: the body as JSON when
// it is JSON, as text otherwise.
func hookData(contentType string, body []byte, query url.Values) map[string]any {
	data := map[string]any{"contentType": contentType}
	var parsed any
	switch {
	case len(body) == 0:
		data["body"] = nil
	case json.Unmarshal(body, &parsed) == nil:
		data["body"] = parsed
	default:
		data["body"] = string(body)
	}
	q := map[string]any{}
	for k, v := range query {
		if len(v) > 0 {
			q[k] = v[0]
		}
	}
	data["query"] = q
	return data
}

// ------------------------------------------------------------- recipients

// checkRecipients checks the To list of an e-mail or notify step: fixed
// entries must be members' ids or, when addresses are allowed, addresses.
func checkRecipients(ctx context.Context, env *Env, index int, to []api.AutomationValue, addresses bool) error {
	if len(to) == 0 {
		return kernel.Invalid("The action needs at least one recipient.")
	}
	if len(to) > maxRecipients {
		return kernel.Invalid(fmt.Sprintf("An action has at most %d recipients.", maxRecipients))
	}
	var members []uuid.UUID
	for _, v := range to {
		if !given(&v) {
			return kernel.Invalid("A recipient is empty.")
		}
		if err := env.CheckValue(ctx, index, v); err != nil {
			return err
		}
		if v.Ref != "" || v.Template != "" {
			continue
		}
		s, ok := v.Value.(string)
		if !ok {
			return kernel.Invalid("A recipient is a member or an e-mail address.")
		}
		if id, err := uuid.Parse(s); err == nil {
			members = append(members, id)
			continue
		}
		if !addresses {
			return kernel.Invalid("A recipient is not a member of the workspace.")
		}
		if _, err := parseAddress(s); err != nil {
			return err
		}
	}
	if len(members) == 0 {
		return nil
	}
	found, err := env.s.members(ctx, env.WorkspaceID, members)
	if err != nil {
		return err
	}
	for _, id := range members {
		if _, ok := found[id]; !ok {
			return kernel.Invalid("A recipient is not a member of the workspace.")
		}
	}
	return nil
}

func parseAddress(s string) (string, error) {
	addr, err := netmail.ParseAddress(strings.TrimSpace(s))
	if err != nil || strings.ContainsAny(s, "\r\n") {
		return "", kernel.Invalid(fmt.Sprintf("\"%s\" is not an e-mail address.", s))
	}
	return addr.Address, nil
}

// member is a member of a workspace as a step reaches them.
type member struct {
	Name  string
	Email string
}

// members returns the members of a workspace among ids, by id.
func (s *Service) members(ctx context.Context, workspaceID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]member, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT u.id, u.name, u.email FROM deskdb.memberships m
		JOIN deskdb.users u ON u.id = m.user_id
		WHERE m.workspace_id = $1 AND m.user_id = ANY($2) AND u.disabled_at IS NULL`, workspaceID, ids)
	if err != nil {
		return nil, fmt.Errorf("automations: read members: %w", err)
	}
	defer rows.Close()
	out := map[uuid.UUID]member{}
	for rows.Next() {
		var id uuid.UUID
		var m member
		if err := rows.Scan(&id, &m.Name, &m.Email); err != nil {
			return nil, err
		}
		out[id] = m
	}
	return out, rows.Err()
}

// flatten turns resolved recipients into strings: a list gives its items, a
// text with commas or semicolons its parts, a linked record or collaborator
// object its id.
func flatten(v any, out *[]string) {
	switch x := v.(type) {
	case nil:
	case string:
		for _, part := range strings.FieldsFunc(x, func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
			if p := strings.TrimSpace(part); p != "" {
				*out = append(*out, p)
			}
		}
	case []any:
		for _, item := range x {
			flatten(item, out)
		}
	case map[string]any:
		if id, ok := x["id"].(string); ok {
			*out = append(*out, id)
		}
	default:
		*out = append(*out, text(x))
	}
}

// recipients resolves a step's To list: member ids found in the workspace,
// and, when allowed, e-mail addresses. Anything else fails the step.
func (r *Run) recipients(ctx context.Context, to []api.AutomationValue, addresses bool) (map[uuid.UUID]member, []string, error) {
	var raw []string
	for _, v := range to {
		flatten(r.Resolve(v), &raw)
	}
	var ids []uuid.UUID
	var emails []string
	for _, s := range raw {
		if id, err := uuid.Parse(s); err == nil {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
			continue
		}
		if !addresses {
			return nil, nil, kernel.Invalid(fmt.Sprintf("\"%s\" is not a member of the workspace.", s))
		}
		addr, err := parseAddress(s)
		if err != nil {
			return nil, nil, err
		}
		if !slices.Contains(emails, addr) {
			emails = append(emails, addr)
		}
	}
	if len(ids)+len(emails) > maxRecipients {
		return nil, nil, kernel.Invalid(fmt.Sprintf("The step has more than %d recipients.", maxRecipients))
	}
	found := map[uuid.UUID]member{}
	if len(ids) > 0 {
		var err error
		if found, err = r.s.members(ctx, r.WorkspaceID, ids); err != nil {
			return nil, nil, err
		}
		for _, id := range ids {
			if _, ok := found[id]; !ok {
				return nil, nil, kernel.Invalid(fmt.Sprintf("%s is not a member of the workspace.", id))
			}
		}
	}
	if len(found)+len(emails) == 0 {
		return nil, nil, kernel.Invalid("The step has no recipient: the references it names are empty.")
	}
	return found, emails, nil
}

// cut shortens a text to at most n characters.
func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// oneLine makes a text fit a subject or a title.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// ------------------------------------------------------------- e-mail

// emailAction sends an e-mail through the mailer, to members and addresses.
type emailAction struct{}

func (emailAction) Validate(ctx context.Context, env *Env, index int, def *api.AutomationAction) error {
	clearRecord(def)
	def.URL, def.Method, def.Headers = "", "", nil
	if err := checkRecipients(ctx, env, index, def.To, true); err != nil {
		return err
	}
	if !given(def.Subject) {
		return kernel.Invalid("The e-mail needs a subject.")
	}
	if !given(def.Body) {
		return kernel.Invalid("The e-mail needs a text.")
	}
	if err := env.CheckValue(ctx, index, *def.Subject); err != nil {
		return err
	}
	return env.CheckValue(ctx, index, *def.Body)
}

// mailData is what the automation template shows.
type mailData struct {
	Subject    string
	Body       string
	Automation string
}

func (emailAction) Run(ctx context.Context, run *Run, def api.AutomationAction) (map[string]any, map[string]any, error) {
	subject := cut(oneLine(text(run.Resolve(*def.Subject))), maxSubject)
	body := cut(text(run.Resolve(*def.Body)), maxEmailBody)
	input := map[string]any{"subject": subject, "body": body}
	members, emails, err := run.recipients(ctx, def.To, true)
	if err != nil {
		return input, nil, err
	}
	to := slices.Clone(emails)
	for _, m := range members {
		if addr, err := parseAddress(m.Email); err == nil && !slices.Contains(to, addr) {
			to = append(to, addr)
		}
	}
	slices.Sort(to)
	input["to"] = to
	if subject == "" {
		return input, nil, kernel.Invalid("The subject is empty.")
	}
	if run.s.mail == nil {
		return input, nil, kernel.Invalid("The server cannot send e-mail.")
	}
	err = pgx.BeginFunc(ctx, run.s.pool, func(tx pgx.Tx) error {
		if err := run.s.reserveEmails(ctx, tx, run.WorkspaceID, len(emails)); err != nil {
			return err
		}
		for _, addr := range to {
			if _, err := run.s.mail.Send(ctx, tx, mail.Message{
				To: addr, Template: mailTemplate, Lang: mail.UserLang(ctx, tx, addr),
				Data: mailData{Subject: subject, Body: body, Automation: run.Name},
			}); err != nil {
				return kernel.Invalid("The e-mail could not be sent: " + err.Error())
			}
		}
		return nil
	})
	if err != nil {
		return input, nil, err
	}
	return input, map[string]any{"sent": len(to)}, nil
}

// reserveEmails counts e-mails to addresses outside the workspace against
// the workspace's hourly quota, in the transaction that queues them. The
// counter lives in the database, so the quota holds across processes.
func (s *Service) reserveEmails(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID, n int) error {
	if n == 0 {
		return nil
	}
	var sent int
	err := tx.QueryRow(ctx, `
		INSERT INTO deskdb.automation_email_quota AS q (workspace_id, hour, sent)
		SELECT $1::uuid, date_trunc('hour', now()), $2::int WHERE $2::int <= $3::int
		ON CONFLICT (workspace_id, hour) DO UPDATE SET sent = q.sent + EXCLUDED.sent
		WHERE q.sent + EXCLUDED.sent <= $3::int
		RETURNING q.sent`, workspaceID, n, s.opts.EmailHourly).Scan(&sent)
	if errors.Is(err, pgx.ErrNoRows) {
		return kernel.Invalid(fmt.Sprintf(
			"This workspace's automations may send at most %d e-mails an hour to addresses outside it, and that limit is used up. Try again later.",
			s.opts.EmailHourly))
	}
	if err != nil {
		return fmt.Errorf("automations: count e-mail: %w", err)
	}
	return nil
}

// ------------------------------------------------------------- notify

// notifyAction tells members in the app, through the notification centre.
type notifyAction struct{}

func (notifyAction) Validate(ctx context.Context, env *Env, index int, def *api.AutomationAction) error {
	clearRecord(def)
	def.URL, def.Method, def.Headers = "", "", nil
	if err := checkRecipients(ctx, env, index, def.To, false); err != nil {
		return err
	}
	for _, v := range []*api.AutomationValue{def.Subject, def.Body} {
		if given(v) {
			if err := env.CheckValue(ctx, index, *v); err != nil {
				return err
			}
		}
	}
	if !given(def.Body) && !given(def.Subject) {
		return kernel.Invalid("The notification needs a title or a message.")
	}
	return nil
}

func (notifyAction) Run(ctx context.Context, run *Run, def api.AutomationAction) (map[string]any, map[string]any, error) {
	// The run keeps the text as the owner sees it. Each member is told the
	// text as they see it: fields their rules hide are left out.
	title, message := renderNotice(run.Data, run.Name, def)
	input := map[string]any{"title": title, "message": message}
	members, _, err := run.recipients(ctx, def.To, false)
	if err != nil {
		return input, nil, err
	}
	ids := make([]string, 0, len(members))
	for id := range members {
		ids = append(ids, id.String())
	}
	slices.Sort(ids)
	input["to"] = ids
	if run.s.notifier == nil {
		return input, nil, kernel.Invalid("The server cannot send notifications.")
	}
	target := notifications.Target{WorkspaceID: run.WorkspaceID, BaseID: run.BaseID, AutomationID: run.AutomationID}
	if table, record := run.triggerRecord(); table != uuid.Nil && record != uuid.Nil {
		target = notifications.Target{WorkspaceID: run.WorkspaceID, TableID: table, RecordID: record}
	}
	texts := map[uuid.UUID][2]string{}
	quoted := map[uuid.UUID][2][]uuid.UUID{}
	for id := range members {
		data, err := run.dataFor(ctx, id)
		if err != nil {
			return input, nil, err
		}
		t, m := renderNotice(data, run.Name, def)
		texts[id] = [2]string{t, m}
		// The texts may quote any value the member was given: the inbox
		// checks those fields again each time it is read (review AS3).
		fields := valueFields(data)
		var q [2][]uuid.UUID
		if readsData(def.Subject) {
			q[0] = fields
		}
		if readsData(def.Body) {
			q[1] = fields
		}
		quoted[id] = q
	}
	notified := 0
	err = pgx.BeginFunc(ctx, run.s.pool, func(tx pgx.Tx) error {
		for id := range members {
			sent, err := run.s.notifier.Notify(ctx, tx, notifications.Notification{
				Recipient: id, Kind: notifications.KindAutomationNotify, Target: target,
				Title: texts[id][0], Excerpt: texts[id][1],
				TitleFields: quoted[id][0], ExcerptFields: quoted[id][1],
			})
			if err != nil {
				return err
			}
			if sent != uuid.Nil {
				notified++
			}
		}
		return nil
	})
	if err != nil {
		return input, nil, err
	}
	return input, map[string]any{"notified": notified}, nil
}

// renderNotice fills in the title and message of a notify step from data.
func renderNotice(data map[string]any, automation string, def api.AutomationAction) (title, message string) {
	if given(def.Subject) {
		title = oneLine(text(resolve(data, *def.Subject)))
	}
	if title == "" {
		title = automation
	}
	if given(def.Body) {
		message = text(resolve(data, *def.Body))
	}
	return title, message
}

// readsData reports whether a value of an action reads the run's data: a
// reference, or a template with one.
func readsData(v *api.AutomationValue) bool {
	return v != nil && (v.Ref != "" || strings.Contains(v.Template, "{{"))
}

// valueFields lists the fields whose values the run's data holds: the keys of
// every record's "values", wherever it is (the trigger's record and the
// records steps returned). They are the fields a text built from the data may
// quote.
func valueFields(data map[string]any) []uuid.UUID {
	var out []uuid.UUID
	seen := map[uuid.UUID]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for key, item := range v {
				if values, ok := item.(map[string]any); ok && key == "values" {
					for k := range values {
						if id, err := uuid.Parse(k); err == nil && !seen[id] {
							seen[id] = true
							out = append(out, id)
						}
					}
				}
				walk(item)
			}
		case []any:
			for _, item := range v {
				walk(item)
			}
		}
	}
	walk(data)
	slices.SortFunc(out, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return out
}

// dataFor is the run's data as one member sees it: the values of fields
// their table and field rules hide are left out of the trigger's record and
// of what record steps returned.
func (r *Run) dataFor(ctx context.Context, userID uuid.UUID) (map[string]any, error) {
	raw, err := json.Marshal(r.Data)
	if err != nil {
		return nil, err
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	seen := map[uuid.UUID]tables.Visibility{}
	filter := func(table uuid.UUID, holder any, key string) error {
		rec, ok := holder.(map[string]any)
		if !ok {
			return nil
		}
		vis, ok := seen[table]
		if !ok {
			var err error
			if vis, err = r.s.tables.Visibility(ctx, r.s.pool, userID, table); err != nil {
				return err
			}
			seen[table] = vis
		}
		if rec, ok := rec[key].(map[string]any); ok {
			if values, ok := rec["values"].(map[string]any); ok {
				rec["values"] = vis.Values(values)
			}
		}
		return nil
	}
	if t := r.s.triggers[r.trigger.Type]; t != nil {
		if table, _ := t.Record(r.trigger); table != nil {
			trigger, _ := data["trigger"].(map[string]any)
			for _, key := range []string{"record", "previous"} {
				if err := filter(*table, trigger, key); err != nil {
					return nil, err
				}
			}
		}
	}
	steps, _ := data["steps"].([]any)
	for i, step := range steps {
		if i < len(r.automation.Actions) && r.automation.Actions[i].TableID != nil {
			if err := filter(*r.automation.Actions[i].TableID, step, "record"); err != nil {
				return nil, err
			}
		}
	}
	return data, nil
}

// triggerRecord returns the table and record a run's trigger is about, if
// the record still exists.
func (r *Run) triggerRecord() (uuid.UUID, uuid.UUID) {
	t := r.s.triggers[r.trigger.Type]
	if t == nil {
		return uuid.Nil, uuid.Nil
	}
	table, live := t.Record(r.trigger)
	if table == nil || !live {
		return uuid.Nil, uuid.Nil
	}
	s, _ := lookup(r.Data, "trigger.record.id").(string)
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, uuid.Nil
	}
	return *table, id
}

// ------------------------------------------------------------- call a URL

// urlAction calls a URL through the outbound guard.
type urlAction struct{}

// headerName is what an HTTP header name may be (RFC 9110 token).
var headerName = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")

// reservedHeaders are set by the client and may not be chosen.
var reservedHeaders = []string{"host", "content-length", "transfer-encoding", "connection", "upgrade", "te", "trailer", "keep-alive", "proxy-authorization", "proxy-connection", "deskdb-automation-chain"}

var methods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

func (urlAction) Validate(ctx context.Context, env *Env, index int, def *api.AutomationAction) error {
	clearRecord(def)
	def.To, def.Subject = nil, nil
	if def.Method == "" {
		def.Method = http.MethodPost
	}
	def.Method = strings.ToUpper(def.Method)
	if !slices.Contains(methods, def.Method) {
		return kernel.Invalid("The method is GET, POST, PUT, PATCH or DELETE.")
	}
	def.URL = strings.TrimSpace(def.URL)
	if def.URL == "" {
		return kernel.Invalid("The action needs a URL.")
	}
	if err := env.CheckValue(ctx, index, api.AutomationValue{Template: def.URL}); err != nil {
		return err
	}
	// The part before the first reference must already say where the call
	// goes, so a reference cannot change the scheme or the host.
	fixedPart, _, templated := strings.Cut(def.URL, "{{")
	if _, rest, ok := strings.Cut(fixedPart, "://"); templated && (!ok || !strings.Contains(rest, "/")) {
		return kernel.Invalid("References may appear in the URL's path and query only, after the host and a /.")
	}
	u, err := url.Parse(fixedPart)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return kernel.Invalid("The URL must start with http:// or https:// and a host.")
	}
	if port := u.Port(); port != "" && !outbound.PortAllowed(port) {
		return kernel.Invalid(fmt.Sprintf("The URL's port %s cannot be called: %s", port, callError(outbound.ErrPort)))
	}
	if !env.running && env.s.outbound != nil {
		if err := env.s.outbound.CheckHost(ctx, u.Hostname()); err != nil {
			return kernel.Invalid(fmt.Sprintf("The URL's host %s cannot be called: %s", u.Hostname(), callError(err)))
		}
	}
	seen := map[string]bool{}
	for _, h := range def.Headers {
		name := strings.ToLower(strings.TrimSpace(h.Name))
		if !headerName.MatchString(h.Name) {
			return kernel.Invalid(fmt.Sprintf("\"%s\" is not a header name.", h.Name))
		}
		if slices.Contains(reservedHeaders, name) {
			return kernel.Invalid(fmt.Sprintf("The header \"%s\" is set by the server.", h.Name))
		}
		if seen[name] {
			return kernel.Invalid(fmt.Sprintf("The header \"%s\" is given twice.", h.Name))
		}
		seen[name] = true
		if strings.ContainsAny(h.Value, "\r\n") {
			return kernel.Invalid(fmt.Sprintf("The header \"%s\" has a line break.", h.Name))
		}
		if h.Secret {
			if h.Value == "" && h.SecretID == "" {
				return kernel.Invalid(fmt.Sprintf("The secret header \"%s\" needs a value.", h.Name))
			}
			continue
		}
		if err := env.CheckValue(ctx, index, api.AutomationValue{Template: h.Value}); err != nil {
			return err
		}
	}
	if def.Method == http.MethodGet {
		def.Body = nil
	}
	if given(def.Body) {
		return env.CheckValue(ctx, index, *def.Body)
	}
	def.Body = nil
	return nil
}

// CheckStepRef offers steps.<n>.status and steps.<n>.body with anything
// inside it.
func (urlAction) CheckStepRef(_ context.Context, _ *Env, _ api.AutomationAction, path []string) (bool, error) {
	return (len(path) == 1 && path[0] == "status") || (len(path) >= 1 && path[0] == "body"), nil
}

// callError says why a call failed without repeating the URL, which may
// carry credentials in its query.
func callError(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	switch {
	case errors.Is(err, outbound.ErrSelf):
		return "it is this server's own address, and a call to itself could start the run again and again."
	case errors.Is(err, outbound.ErrBlocked):
		return "its address is not allowed (private and internal addresses are refused)."
	case errors.Is(err, outbound.ErrPort):
		return "its port is not allowed (only 80, 443 and ports from 1024 up can be called)."
	case errors.Is(err, outbound.ErrResponseTooLarge):
		return "the response is too large."
	case errors.Is(err, context.DeadlineExceeded):
		return "it did not answer in time."
	}
	return err.Error()
}

func (urlAction) Run(ctx context.Context, run *Run, def api.AutomationAction) (map[string]any, map[string]any, error) {
	target := render(run.Data, def.URL)
	input := map[string]any{"method": def.Method, "url": target}
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return input, nil, kernel.Invalid("The URL is not valid.")
	}
	var body io.Reader
	var sent any
	contentType := ""
	if given(def.Body) {
		v := run.Resolve(*def.Body)
		switch x := v.(type) {
		case string:
			body, sent, contentType = strings.NewReader(x), x, "text/plain; charset=utf-8"
			if json.Valid([]byte(x)) {
				contentType = "application/json"
			}
		default:
			raw, err := json.Marshal(x)
			if err != nil {
				return input, nil, kernel.Invalid("The body cannot be sent as JSON.")
			}
			body, sent, contentType = strings.NewReader(string(raw)), x, "application/json"
		}
		input["body"] = sent
	}
	req, err := http.NewRequestWithContext(ctx, def.Method, target, body)
	if err != nil {
		return input, nil, kernel.Invalid("The URL is not valid.")
	}
	req.Header.Set("User-Agent", "deskdb-automation/1")
	if chain := run.s.sealChain(run); chain != "" {
		req.Header.Set(ChainHeader, chain)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	shown := map[string]string{}
	var secrets map[string]string
	for _, h := range def.Headers {
		value := h.Value
		if h.Secret {
			if secrets == nil {
				if secrets, err = run.s.openSecrets(run.automation); err != nil {
					return input, nil, kernel.Invalid("The secret headers cannot be read.")
				}
			}
			value = secrets[h.SecretID]
			if value == "" {
				// A copy made by a snapshot fork has no secret values.
				return input, nil, kernel.Invalid(fmt.Sprintf("The secret header \"%s\" has no value. Enter it again in the automation.", h.Name))
			}
			shown[h.Name] = "••••••"
		} else {
			value = oneLine(render(run.Data, value))
			shown[h.Name] = value
		}
		req.Header.Set(h.Name, value)
	}
	if len(shown) > 0 {
		input["headers"] = shown
	}
	if run.s.outbound == nil {
		return input, nil, kernel.Invalid("The server cannot call URLs.")
	}
	started := time.Now()
	// M5-S15: the key exchange group of the connection goes into the step's output.
	traced, seen := tlsseen.Trace(req.Context())
	resp, err := run.s.outbound.Do(req.WithContext(traced))
	if err != nil {
		var out map[string]any
		if g := seen.Group(); g != "" {
			out = map[string]any{"tlsGroup": g}
		}
		return input, out, kernel.Invalid("The call failed: " + callError(err))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseKept+1))
	if err != nil && !errors.Is(err, outbound.ErrResponseTooLarge) {
		return input, nil, kernel.Invalid("The response could not be read: " + callError(err))
	}
	truncated := len(raw) > maxResponseKept
	if truncated {
		raw = raw[:maxResponseKept]
	}
	output := map[string]any{"status": resp.StatusCode, "durationMs": time.Since(started).Milliseconds()}
	if g := seen.Group(); g != "" {
		output["tlsGroup"] = g
	}
	var parsed any
	if !truncated && len(raw) > 0 && json.Unmarshal(raw, &parsed) == nil {
		output["body"] = parsed
	} else if len(raw) > 0 {
		output["body"] = strings.ToValidUTF8(string(raw), "�")
	}
	if truncated {
		output["truncated"] = true
	}
	if resp.StatusCode >= 300 {
		return input, output, kernel.Invalid(fmt.Sprintf("The server answered %d %s.", resp.StatusCode, http.StatusText(resp.StatusCode)))
	}
	return input, output, nil
}
