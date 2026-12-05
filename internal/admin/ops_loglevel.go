package admin

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// ModuleLevel is the log level of one module.
type ModuleLevel struct {
	Name  string `json:"name"`
	Level string `json:"level" enum:"debug,info,warn,error" doc:"The level in effect."`
	// Own is true when the module has a level of its own, false when it
	// follows the global one.
	Own bool `json:"own"`
}

// LogLevelState is the log levels of the running server.
type LogLevelState struct {
	Global string `json:"global" enum:"debug,info,warn,error"`
	// Start is the level the server started with (DESKDB_LOG_LEVEL) and
	// returns to after a restart.
	Start   string        `json:"start" enum:"debug,info,warn,error"`
	Modules []ModuleLevel `json:"modules"`
}

// LogLevelChange asks for new levels. Every part is optional.
type LogLevelChange struct {
	Global *string `json:"global,omitempty" enum:"debug,info,warn,error" doc:"The level of every module that has none of its own."`
	// Modules maps a module name to a level, or to "" (or "default") to make
	// it follow the global level again.
	Modules map[string]string `json:"modules,omitempty" doc:"Levels by module name. An empty level or default removes a module's own level."`
}

var moduleName = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,39}$`)

// LogLevelState reads the levels.
func (o *Ops) LogLevelState() LogLevelState {
	over := o.levels.Overrides()
	state := LogLevelState{
		Global:  kernel.LogLevelName(o.levels.Global()),
		Start:   o.cfg.LogLevel,
		Modules: []ModuleLevel{},
	}
	for _, name := range o.levels.Modules() {
		_, own := over[name]
		state.Modules = append(state.Modules, ModuleLevel{Name: name, Level: kernel.LogLevelName(o.levels.Level(name)), Own: own})
	}
	return state
}

// ApplyLogLevels changes the levels and records the change. actor is nil
// when `deskdb loglevel` did it; via says which way it came.
func (o *Ops) ApplyLogLevels(ctx context.Context, actor *uuid.UUID, via string, change LogLevelChange) (LogLevelState, error) {
	// Check everything before changing anything.
	var global *string
	if change.Global != nil {
		if _, err := kernel.ParseLogLevel(*change.Global); err != nil {
			return LogLevelState{}, kernel.Invalid(err.Error() + ".")
		}
		global = change.Global
	}
	for name, level := range change.Modules {
		if !moduleName.MatchString(name) || !o.levels.Knows(name) {
			return LogLevelState{}, kernel.Invalid("There is no log module called " + name + ". Known: " + strings.Join(o.levels.Modules(), ", ") + ".")
		}
		if level != "" && level != "default" {
			if _, err := kernel.ParseLogLevel(level); err != nil {
				return LogLevelState{}, kernel.Invalid(err.Error() + ".")
			}
		}
	}
	if global == nil && len(change.Modules) == 0 {
		return o.LogLevelState(), nil
	}
	details := map[string]any{"via": via}
	if global != nil {
		lv, _ := kernel.ParseLogLevel(*global)
		o.levels.SetGlobal(lv)
		details["global"] = *global
	}
	if len(change.Modules) > 0 {
		applied := map[string]string{}
		for _, name := range slices.Sorted(maps.Keys(change.Modules)) {
			level := change.Modules[name]
			if level == "" || level == "default" {
				o.levels.ClearModule(name)
				applied[name] = ""
				continue
			}
			lv, _ := kernel.ParseLogLevel(level)
			o.levels.SetModule(name, lv)
			applied[name] = level
		}
		details["modules"] = applied
	}
	if err := audit.Record(ctx, o.pool, audit.Entry{
		ActorID: actor, Action: audit.AdminLogLevelChange, ObjectType: "instance", ObjectID: "log", Details: details,
	}); err != nil {
		return LogLevelState{}, err
	}
	return o.LogLevelState(), nil
}

type logLevelsOutput struct{ Body LogLevelState }

type setLogLevelsInput struct{ Body LogLevelChange }

func (o *Ops) getLogLevels(_ context.Context, _ *auth.Empty, _ auth.Actor) (*logLevelsOutput, error) {
	return &logLevelsOutput{Body: o.LogLevelState()}, nil
}

func (o *Ops) setLogLevels(ctx context.Context, in *setLogLevelsInput, actor auth.Actor) (*logLevelsOutput, error) {
	id := actor.UserID
	state, err := o.ApplyLogLevels(ctx, &id, "admin", in.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &logLevelsOutput{Body: state}, nil
}

// ControlHandler is what `deskdb loglevel` talks to: the same levels as the
// admin panel, on a socket that only the server's own user can open. It is
// served on a Unix socket in the data directory, never on the network.
func (o *Ops) ControlHandler() http.Handler {
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /loglevel", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusOK, o.LogLevelState())
	})
	mux.HandleFunc("PUT /loglevel", func(w http.ResponseWriter, r *http.Request) {
		var change LogLevelChange
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&change); err != nil {
			reply(w, http.StatusBadRequest, map[string]string{"error": "the request is not valid JSON"})
			return
		}
		state, err := o.ApplyLogLevels(r.Context(), nil, "cli", change)
		if err != nil {
			status := http.StatusInternalServerError
			var invalid *kernel.InvalidError
			if errors.As(err, &invalid) {
				status = http.StatusUnprocessableEntity
			}
			reply(w, status, map[string]string{"error": errorText(err)})
			return
		}
		reply(w, http.StatusOK, state)
	})
	o.kitControl(mux)      // M5-S03
	o.reset2FAControl(mux) // M5-S11
	o.ballastControl(mux)  // M5-S08
	return mux
}

// errorText is an error in words for the command line: the reason of an
// invalid request, else a plain failure.
func errorText(err error) string {
	var invalid *kernel.InvalidError
	if errors.As(err, &invalid) {
		return invalid.Reason
	}
	return "the change failed; see the server log"
}
