package automations

// The buttons of pages (M8-P04): the trigger button.pressed, the press
// endpoint, and the state of a run as the person who pressed sees it.
//
// A press grants one thing: to start the run that the stored page and the
// automation agree on. The request names a page, a block and at most a record.
// The table, the automation and everything else come from what is stored.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/pages/blocks"
	"github.com/Delogon/deskdb/internal/tables"
)

// TriggerButtonPressed is the trigger of a button on a page.
const TriggerButtonPressed = "button.pressed"

// pressesPerMinute bounds how often one person presses one button.
const pressesPerMinute = 10

// buttonTrigger fires when somebody presses a button that names the
// automation. With a table, the run gets the record selected on the page.
type buttonTrigger struct{}

func (buttonTrigger) Validate(ctx context.Context, env *Env, def *api.AutomationTrigger) error {
	def.FieldIDs, def.ViewID, def.Schedule = nil, nil, nil
	if def.TableID != nil {
		if _, err := env.Table(ctx, *def.TableID); err != nil {
			return err
		}
	}
	if (def.PageID == nil) != (def.BlockID == "") {
		return kernel.Invalid("A button trigger names a page and a block, or neither.")
	}
	// A page deleted later only leaves the automation without its button, so
	// a run does not check it again.
	if def.PageID == nil || env.running {
		return nil
	}
	// The same rule as for opening it: a page the person does not see cannot
	// be named.
	p, _, err := env.s.pages.Open(ctx, env.s.pool, env.Actor, *def.PageID)
	if kernel.AsNotFound(err) || (err == nil && p.BaseID != env.BaseID) {
		return kernel.Invalid("The page the button trigger names is not in this base.")
	}
	if err != nil {
		return fmt.Errorf("automations: find the button's page: %w", err)
	}
	return nil
}

func (buttonTrigger) Record(def api.AutomationTrigger) (*uuid.UUID, bool) {
	return def.TableID, def.TableID != nil
}

// CheckRef offers trigger.pressedBy (a user id), trigger.page,
// trigger.blockId and, with a table, trigger.tableId.
func (buttonTrigger) CheckRef(_ context.Context, _ *Env, def api.AutomationTrigger, path []string) (bool, error) {
	if len(path) != 1 {
		return false, nil
	}
	switch path[0] {
	case "pressedBy", "page", "blockId":
		return true, nil
	case "tableId":
		return def.TableID != nil, nil
	}
	return false, nil
}

// ------------------------------------------------------------- pressing

// Pages opens a page for a person, as internal/pages does.
type Pages interface {
	Open(ctx context.Context, q db.Querier, actor auth.Actor, pageID uuid.UUID) (pages.Stored, *tables.Access, error)
}

// SetPages installs the pages module, which the press endpoint reads buttons
// from. Call it while the app is built.
func (s *Service) SetPages(p Pages) { s.pages = p }

// button returns a button of a page as the actor sees it. A page or a button
// the actor does not see is answered like one that does not exist.
func (s *Service) button(ctx context.Context, actor auth.Actor, pageID uuid.UUID, blockID string) (pages.Stored, blocks.ButtonProps, error) {
	var none blocks.ButtonProps
	p, access, err := s.pages.Open(ctx, s.pool, actor, pageID)
	if kernel.AsNotFound(err) {
		return pages.Stored{}, none, kernel.NotFound("page")
	}
	if err != nil {
		return pages.Stored{}, none, err
	}
	for _, b := range p.Document.Blocks {
		if b.ID != blockID || b.Type != blocks.TypeButton {
			continue
		}
		typ, ok := pages.TypeOf(b.Type)
		if !ok {
			break
		}
		decoded, err := typ.Decode(b.Props)
		if err != nil {
			break
		}
		props := *decoded.(*blocks.ButtonProps)
		// A button about a hidden table says nothing to this person.
		if props.TableID != nil && !access.TableVisible(*props.TableID) {
			break
		}
		return p, props, nil
	}
	return pages.Stored{}, none, kernel.NotFound("button")
}

// mayPress checks that the actor may change records where the button acts:
// its table, or without one the base. A button runs for a signed-in person
// only, never for an API token or an agent. The token is refused last, so
// that it learns nothing the role would not.
func (s *Service) mayPress(ctx context.Context, actor auth.Actor, p pages.Stored, props blocks.ButtonProps) error {
	if props.TableID == nil {
		if _, err := s.tables.AuthorizeBase(ctx, s.pool, actor, p.WorkspaceID, p.BaseID, authz.ActionRecordWrite, false); err != nil {
			return err
		}
	} else {
		t, err := s.tables.Get(ctx, actor, *props.TableID, authz.ActionRecordWrite)
		if kernel.AsNotFound(err) || (err == nil && t.BaseID != p.BaseID) {
			return kernel.Conflict("The table of this button no longer exists.")
		}
		if err != nil {
			return err
		}
	}
	if actor.ViaToken() {
		return kernel.Forbidden("API tokens cannot press buttons. Sign in to the web app instead.")
	}
	return nil
}

// Press starts the run of the automation that a page's button names, with the
// record selected on the page when the button acts on one.
func (s *Service) Press(ctx context.Context, actor auth.Actor, pageID uuid.UUID, blockID string, recordID *uuid.UUID) (api.ButtonPress, error) {
	p, props, err := s.button(ctx, actor, pageID, blockID)
	if err != nil {
		return api.ButtonPress{}, err
	}
	if err := s.mayPress(ctx, actor, p, props); err != nil {
		return api.ButtonPress{}, err
	}
	if props.Action.Type != blocks.ButtonRunAutomation || props.Action.AutomationID == nil {
		return api.ButtonPress{}, kernel.Invalid("This button does not run an automation.")
	}
	if err := tables.RefuseWhileRestoring(ctx, s.pool, p.BaseID); err != nil {
		return api.ButtonPress{}, err
	}
	if recordID != nil {
		if props.TableID == nil || props.Record == "" {
			return api.ButtonPress{}, kernel.Invalid("This button acts on no record.")
		}
		if _, err := s.records.Get(ctx, actor, *props.TableID, *recordID); err != nil {
			return api.ButtonPress{}, err
		}
	}

	run := pending{id: kernel.NewID(), automationID: *props.Action.AutomationID}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The share lock keeps the automation as checked until the run is queued.
		a, err := scan(tx.QueryRow(ctx, `SELECT `+columns+` FROM deskdb.automations WHERE id = $1 FOR SHARE`, run.automationID))
		if err != nil && !kernel.AsNotFound(err) {
			return err
		}
		if err != nil || a.BaseID != p.BaseID || a.Trigger.Type != TriggerButtonPressed ||
			(a.Trigger.PageID != nil && (*a.Trigger.PageID != p.ID || a.Trigger.BlockID != blockID)) {
			return kernel.Conflict("The automation of this button is not set up for it. Ask somebody who can edit the page.")
		}
		if !a.Enabled {
			return kernel.Conflict("The automation of this button is turned off.")
		}
		run.trigger = firing(TriggerButtonPressed)
		run.trigger["pressedBy"] = actor.UserID.String()
		run.trigger["page"] = p.ID.String()
		run.trigger["blockId"] = blockID
		if table := a.Trigger.TableID; table != nil {
			if props.TableID == nil || *props.TableID != *table {
				return kernel.Conflict("The button and its automation are about different tables. Ask somebody who can edit the page.")
			}
			if recordID == nil {
				return kernel.Invalid("Select a record first.")
			}
			run.trigger["tableId"] = table.String()
			run.trigger["record"] = map[string]any{"id": recordID.String()}
		}
		if ok, retry := s.presses.Allow(actor.UserID.String() + "/" + p.ID.String() + "/" + blockID); !ok {
			return kernel.TooMany(retry)
		}
		// A press starts a chain of its own, so the loop and fan-out limits
		// apply to what its steps fire.
		if err := s.enqueue(ctx, tx, nil, uuid.Nil, []pending{run}); err != nil {
			return err
		}
		details := map[string]any{
			"baseId": p.BaseID.String(), "blockId": blockID, "action": props.Action.Type,
			"automationId": a.ID.String(), "runId": run.id.String(),
		}
		if p.Access != pages.AccessDraft { // a draft is its creator's alone
			details["name"] = p.Name
		}
		return audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &p.WorkspaceID, ActorID: &actor.UserID, Action: audit.PageButtonPress,
			ObjectType: "page", ObjectID: p.ID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: details,
		})
	})
	if err != nil {
		return api.ButtonPress{}, err
	}
	return api.ButtonPress{RunID: run.id, Status: StatusQueued}, nil
}

// PressState tells the person who pressed a button how the run went. It needs
// no right to see the automation, so it says nothing that the run holds.
func (s *Service) PressState(ctx context.Context, actor auth.Actor, pageID uuid.UUID, blockID string, runID uuid.UUID) (api.ButtonPress, error) {
	p, props, err := s.button(ctx, actor, pageID, blockID)
	if err != nil {
		return api.ButtonPress{}, err
	}
	if err := s.mayPress(ctx, actor, p, props); err != nil {
		return api.ButtonPress{}, err
	}
	var status string
	var raw []byte
	err = s.pool.QueryRow(ctx, `
		SELECT r.status, r.trigger FROM deskdb.automation_runs r
		JOIN deskdb.automations a ON a.id = r.automation_id
		WHERE r.id = $1 AND a.base_id = $2 AND NOT r.test`, runID, p.BaseID).Scan(&status, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.ButtonPress{}, kernel.NotFound("run")
	}
	if err != nil {
		return api.ButtonPress{}, fmt.Errorf("automations: read the run of a press: %w", err)
	}
	var by struct {
		Type, PressedBy, Page, BlockID string
	}
	if err := json.Unmarshal(raw, &by); err != nil {
		return api.ButtonPress{}, fmt.Errorf("automations: read the run of a press: %w", err)
	}
	if by.Type != TriggerButtonPressed || by.PressedBy != actor.UserID.String() || by.Page != p.ID.String() || by.BlockID != blockID {
		return api.ButtonPress{}, kernel.NotFound("run")
	}
	out := api.ButtonPress{RunID: runID, Status: status}
	switch status {
	case StatusFailed:
		out.Message = "The automation failed. Its owner can see why in its run history."
	case StatusSkipped:
		out.Message = "The automation did nothing: the record does not meet its conditions or is gone, or the automation was turned off."
	}
	return out, nil
}

// RegisterPress mounts the endpoints of page buttons.
func (s *Service) RegisterPress(srv *httpx.Server) {
	path := httpx.APIPrefix + "/pages/{pageId}/blocks/{blockId}/press"

	press := httpx.ProtectedOperation(http.MethodPost, path, "pressButton",
		"Press the button of a page block that runs an automation")
	press.Description = "Needs a signed-in session: API tokens cannot press buttons. The caller must see the page and may change records of the button's table. What runs comes from the stored page. At most 10 presses a minute for each person and button."
	press.DefaultStatus = http.StatusAccepted
	press.Errors = append(press.Errors, http.StatusNotFound, http.StatusConflict, http.StatusTooManyRequests)
	httpx.Register(srv, press, auth.Protected(s.pressHTTP))

	state := httpx.ProtectedOperation(http.MethodGet, path+"/{runId}", "getButtonPress",
		"Say how the run went that you started with a button")
	state.Errors = append(state.Errors, http.StatusNotFound)
	httpx.Register(srv, state, auth.Protected(s.pressStateHTTP))
}

type pressInput struct {
	PageID  uuid.UUID `path:"pageId"`
	BlockID string    `path:"blockId" maxLength:"16"`
	Body    api.ButtonPressInput
}

type pressStateInput struct {
	PageID  uuid.UUID `path:"pageId"`
	BlockID string    `path:"blockId" maxLength:"16"`
	RunID   uuid.UUID `path:"runId"`
}

type pressOutput struct {
	Body api.ButtonPress
}

func (s *Service) pressHTTP(ctx context.Context, in *pressInput, actor auth.Actor) (*pressOutput, error) {
	out, err := s.Press(ctx, actor, in.PageID, in.BlockID, in.Body.RecordID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &pressOutput{Body: out}, nil
}

func (s *Service) pressStateHTTP(ctx context.Context, in *pressStateInput, actor auth.Actor) (*pressOutput, error) {
	out, err := s.PressState(ctx, actor, in.PageID, in.BlockID, in.RunID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &pressOutput{Body: out}, nil
}
