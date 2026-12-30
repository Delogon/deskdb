package automations

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/webhooks"
)

// ------------------------------------------------------------- test runs

// TestRun runs an automation now, as the actor, with sample trigger data, and
// returns the finished run. It works whether the automation is on or off,
// and its steps really happen: a record it creates exists, an e-mail it sends
// is sent. The run is kept in the history marked as a test and does not
// count towards failure alerts.
func (s *Service) TestRun(ctx context.Context, actor auth.Actor, id uuid.UUID, in api.AutomationTestInput) (api.AutomationRun, error) {
	a, err := s.authorized(ctx, s.pool, actor, id, false)
	if err != nil {
		return api.AutomationRun{}, err
	}
	trigger, err := s.sampleData(ctx, actor, a, in)
	if err != nil {
		return api.AutomationRun{}, err
	}
	raw, err := json.Marshal(trigger)
	if err != nil {
		return api.AutomationRun{}, err
	}
	runID := kernel.NewID()
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.automation_runs (id, automation_id, status, trigger, started_at, test, root_run_id)
			VALUES ($1, $2, 'running', $3, now(), true, $1)`, runID, a.ID, raw); err != nil {
			return fmt.Errorf("automations: start test run: %w", err)
		}
		return s.audit(ctx, tx, actor, a, audit.AutomationTest, map[string]any{"runId": runID})
	})
	if err != nil {
		return api.AutomationRun{}, err
	}

	runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.opts.RunTimeout)
	defer cancel()
	status, steps, reason := s.execute(runCtx, a, runID, trigger, []uuid.UUID{a.ID}, runID, &actor)
	if runCtx.Err() != nil && status == StatusFailed {
		reason = fmt.Sprintf("The run took longer than %s and was stopped. %s", s.opts.RunTimeout, reason)
	}
	if err := s.finish(context.WithoutCancel(ctx), runID, status, trigger, steps, reason); err != nil {
		return api.AutomationRun{}, err
	}
	out, err := s.run(ctx, a.ID, runID)
	if err != nil {
		return out, err
	}
	v, err := s.seeingFor(ctx, actor, a.WorkspaceID, a.BaseID)
	if err != nil {
		return api.AutomationRun{}, err
	}
	v.run(&out)
	return out, nil
}

// sampleData is the trigger data of a test run.
func (s *Service) sampleData(ctx context.Context, actor auth.Actor, a stored, in api.AutomationTestInput) (map[string]any, error) {
	t, ok := s.triggers[a.Trigger.Type]
	if !ok {
		return nil, kernel.Invalid(fmt.Sprintf("There is no trigger of the type \"%s\".", a.Trigger.Type))
	}
	data := firing(a.Trigger.Type)
	days, err := firedOn(ctx, s.pool, []uuid.UUID{a.ID})
	if err != nil {
		return nil, err
	}
	data["firedOn"] = days[a.ID]
	if table, _ := t.Record(a.Trigger); table != nil {
		record, err := s.sampleRecord(ctx, actor, *table, a.Conditions, in.RecordID)
		if err != nil {
			return nil, err
		}
		data["tableId"] = table.String()
		plainRecord, err := plain(record)
		if err != nil {
			return nil, err
		}
		data["record"] = plainRecord
		if a.Trigger.Type == TriggerRecordUpdated {
			changed := make([]string, 0, len(a.Trigger.FieldIDs))
			for _, f := range a.Trigger.FieldIDs {
				changed = append(changed, f.String())
			}
			data["changedFieldIds"] = changed
			data["previous"] = map[string]any{"values": map[string]any{}}
		}
	}
	switch a.Trigger.Type {
	case TriggerRecordCreated, TriggerRecordUpdated, TriggerRecordDeleted:
		data["actor"] = map[string]any{"id": actor.UserID.String()}
	}
	switch a.Trigger.Type {
	case TriggerFormSubmitted:
		if a.Trigger.ViewID != nil {
			data["viewId"] = a.Trigger.ViewID.String()
		}
	case TriggerButtonPressed:
		data["pressedBy"] = actor.UserID.String()
		if a.Trigger.PageID != nil {
			data["page"], data["blockId"] = a.Trigger.PageID.String(), a.Trigger.BlockID
		}
	case TriggerSchedule:
		data["scheduledAt"] = time.Now().UTC().Format(time.RFC3339)
		if a.Trigger.DueFieldID != nil {
			data["creator"] = map[string]any{"id": actor.UserID.String()}
		}
	case TriggerWebhookReceived:
		var body []byte
		if in.Body != nil {
			var err error
			if body, err = json.Marshal(in.Body); err != nil {
				return nil, kernel.Invalid("The sample body is not JSON.")
			}
		}
		for k, v := range hookData("application/json", body, url.Values{}) {
			data[k] = v
		}
	}
	return data, nil
}

// sampleRecord picks the record a test run uses: the one asked for, or the
// first record that matches the conditions, or the first record.
func (s *Service) sampleRecord(ctx context.Context, actor auth.Actor, tableID uuid.UUID, conditions *api.Filter, recordID *uuid.UUID) (api.Record, error) {
	if recordID != nil {
		r, err := s.records.Get(ctx, actor, tableID, *recordID)
		if kernel.AsNotFound(err) {
			return api.Record{}, kernel.Invalid("The sample record does not exist.")
		}
		return r, err
	}
	if conditions != nil {
		page, err := s.records.Query(ctx, actor, tableID, records.Query{Filter: conditions, Limit: 1})
		if err == nil && len(page.Records) > 0 {
			return page.Records[0], nil
		}
	}
	page, err := s.records.Query(ctx, actor, tableID, records.Query{Limit: 1})
	if err != nil {
		return api.Record{}, err
	}
	if len(page.Records) == 0 {
		return api.Record{}, kernel.Invalid("The trigger's table has no record to test with. Add one first.")
	}
	return page.Records[0], nil
}

// run reads one run of an automation.
func (s *Service) run(ctx context.Context, automationID, runID uuid.UUID) (api.AutomationRun, error) {
	runs, err := s.readRuns(ctx, `WHERE automation_id = $1 AND id = $2`, automationID, runID)
	if err != nil {
		return api.AutomationRun{}, err
	}
	if len(runs) == 0 {
		return api.AutomationRun{}, kernel.NotFound("run")
	}
	return runs[0], nil
}

// ------------------------------------------------------------- webhooks

// ChainHeader carries the chain of runs in a request that an automation's
// url.call makes. Its value is sealed with the server's secret key, so only
// this server can make one. A request to a webhook trigger that carries it
// continues the chain instead of starting a new one.
const ChainHeader = "Deskdb-Automation-Chain"

const chainContext = "automation:chain"

// chainLife is how long a chain header is accepted.
const chainLife = 10 * time.Minute

type chainToken struct {
	Chain []uuid.UUID `json:"c"`
	Root  uuid.UUID   `json:"r"`
	Until int64       `json:"u"`
}

// sealChain makes the header value of a run's calls, or "" when the server
// has no secret key.
func (s *Service) sealChain(r *Run) string {
	if s.keyring == nil {
		return ""
	}
	raw, err := json.Marshal(chainToken{Chain: r.chain, Root: r.root, Until: time.Now().Add(chainLife).Unix()})
	if err != nil {
		return ""
	}
	sealed, err := s.keyring.Seal(raw, chainContext)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(sealed)
}

// openChain reads a header value made by sealChain. A value that is missing,
// not ours or expired is not a chain.
func (s *Service) openChain(value string) ([]uuid.UUID, uuid.UUID, bool) {
	if value == "" || s.keyring == nil {
		return nil, uuid.Nil, false
	}
	sealed, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, uuid.Nil, false
	}
	raw, err := s.keyring.Open(sealed, chainContext)
	if err != nil {
		return nil, uuid.Nil, false
	}
	var t chainToken
	if json.Unmarshal(raw, &t) != nil || time.Now().Unix() > t.Until || t.Root == uuid.Nil {
		return nil, uuid.Nil, false
	}
	return t.Chain, t.Root, true
}

// ErrHookSignature is returned for a request to a webhook trigger that
// requires a signature and carries no valid one.
var ErrHookSignature = errors.New("automations: the webhook signature is missing or wrong")

// hookTolerance is how far a signed request's timestamp may be from now.
const hookTolerance = 5 * time.Minute

// Hook is a request received at a webhook trigger's URL.
type Hook struct {
	Token       string
	ContentType string
	Timestamp   string
	Signature   string
	// Chain is the sealed chain a call made by an automation carries in the
	// ChainHeader.
	Chain string
	Body  []byte
	Query url.Values
}

// Receive starts a run of the automation whose webhook URL received a
// request. An unknown or rotated token is not found; an automation that is
// turned off is a conflict.
func (s *Service) Receive(ctx context.Context, h Hook) error {
	hash := kernel.TokenDigest(h.Token)
	if ok, retry := s.hooks.Allow(string(hash)); !ok {
		return kernel.TooMany(retry)
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx, `SELECT `+columns+` FROM deskdb.automations a
			WHERE hook_token_hash = $1 AND trigger_type = $2
			AND EXISTS (SELECT 1 FROM deskdb.bases b WHERE b.id = a.base_id AND b.deleted_at IS NULL)`,
			hash, TriggerWebhookReceived)
		a, err := scan(row)
		if err != nil {
			if kernel.AsNotFound(err) {
				return kernel.NotFound("webhook")
			}
			return err
		}
		// A call that an automation's own run made, perhaps through
		// another server, brings its chain along, so loops through the
		// webhook trigger meet the same limits as loops through writes.
		if chain, root, ok := s.openChain(h.Chain); ok {
			if !allowed(chain, a.ID, a.LoopLimit) {
				return kernel.Conflict("Loop protection stopped this request: the automation started itself too many times.")
			}
			ctx = withChain(ctx, chain, root)
		}
		if a.Trigger.RequireSignature {
			secrets, err := s.openSecrets(a)
			if err != nil {
				return err
			}
			if webhooks.Verify(secrets[keyHookSigning], h.Signature, h.Timestamp, h.Body, time.Now(), hookTolerance) != nil {
				return ErrHookSignature
			}
		}
		return s.Fire(ctx, tx, a.ID, hookData(h.ContentType, h.Body, h.Query))
	})
}
