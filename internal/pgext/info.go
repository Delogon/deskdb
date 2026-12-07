package pgext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// The values of ExtensionInfo.Problem. The web app turns them into sentences; Reason
// is the English detail with versions and error text.
const (
	ProblemNone         = ""
	ProblemNotInstalled = "not_installed" // the server has no files for it
	ProblemOff          = "off"           // extensions.vector is off
	ProblemTooOld       = "too_old"       // older than the minimum version
	ProblemPending      = "pending"       // available; the maintenance process creates it next
	ProblemRefused      = "refused"       // the owner role may not create it
	ProblemFailed       = "failed"        // creating it failed for another reason
	ProblemWrongSchema  = "wrong_schema"  // created outside deskdb_ext
	ProblemNoUsage      = "no_usage"      // the application role cannot use deskdb_ext
)

// ExtensionInfo describes one extension for the admin page and for the code that
// needs to know whether it can be used.
type ExtensionInfo struct {
	Name  string `json:"name"`
	State string `json:"state" enum:"absent,available,ready" doc:"absent: the server has no files for it. available: the server has them but the extension is not created in this database. ready: created."`
	// Version is the created version; AvailableVersion the one the server's
	// files would give.
	Version          string `json:"version"`
	AvailableVersion string `json:"availableVersion"`
	MinVersion       string `json:"minVersion"`
	Schema           string `json:"schema" doc:"The schema the extension was created in; DeskDB needs deskdb_ext."`
	Mode             string `json:"mode" enum:"auto,off" doc:"The setting extensions.vector."`
	// Usable is true when search by meaning can use it (VectorReady).
	Usable  bool   `json:"usable"`
	Problem string `json:"problem" enum:",not_installed,off,too_old,pending,refused,failed,wrong_schema,no_usage" doc:"What keeps it from being usable; empty when it is usable."`
	Reason  string `json:"reason" doc:"The reason in English, with versions and the database's error text."`
	// SQL is what a database administrator runs where DeskDB's owner role may
	// not, or an update the server needs. One statement per entry.
	SQL         []string          `json:"sql"`
	LastAttempt *ExtensionAttempt `json:"lastAttempt,omitempty"`
	// UpdateAvailable is true when the server's files are newer than the
	// created version; the maintenance process applies it.
	UpdateAvailable bool `json:"updateAvailable"`
}

// ExtensionAttempt is what the maintenance process last did to the extension.
type ExtensionAttempt struct {
	At     time.Time `json:"at"`
	Action string    `json:"action" enum:"created,updated,refused,failed"`
	Error  string    `json:"error,omitempty"`
}

// attemptKey names the record in deskdb.instance_settings (a key no setting
// Def declares, so the settings store ignores it).
func attemptKey(name string) string { return "extensions.state." + name }

func (s *Service) readAttempt(ctx context.Context) *ExtensionAttempt {
	var raw []byte
	err := s.db.QueryRow(ctx, `SELECT value FROM deskdb.instance_settings WHERE key = $1`, attemptKey(s.name)).Scan(&raw)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			s.log.Debug("pgext: read the last attempt", "err", err)
		}
		return nil
	}
	var a ExtensionAttempt
	if json.Unmarshal(raw, &a) != nil || a.Action == "" {
		return nil
	}
	return &a
}

func (s *Service) writeAttempt(ctx context.Context, db DB, a ExtensionAttempt) error {
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	_, err = db.Exec(ctx, `
		INSERT INTO deskdb.instance_settings (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = $2, updated_at = now()`, attemptKey(s.name), raw)
	return err
}

func (s *Service) currentMode(ctx context.Context) string {
	if s.mode == nil {
		return "auto"
	}
	if m := s.mode(ctx); m == "off" {
		return "off"
	}
	return "auto"
}

// createSQL is what a database administrator runs to create the extension the
// way DeskDB's owner role would.
func createSQL(name, appRole string) []string {
	return append([]string{
		"CREATE SCHEMA IF NOT EXISTS " + Schema + ";",
		"CREATE EXTENSION IF NOT EXISTS " + name + " SCHEMA " + Schema + ";",
		"GRANT USAGE ON SCHEMA " + Schema + " TO " + appRole + ";",
	}, basesGrant(appRole)...)
}

// basesGrant is the grant for the role that owns the base tables, in the
// split-role setup (the application role is deskdb_app there).
func basesGrant(appRole string) []string {
	if appRole != "deskdb_app" {
		return nil
	}
	return []string{"GRANT USAGE ON SCHEMA " + Schema + " TO deskdb_bases;"}
}

func (s *Service) describe(ctx context.Context, r reading) ExtensionInfo {
	in := ExtensionInfo{
		Name: s.name, State: Absent.String(), Version: r.installed, AvailableVersion: r.available,
		MinVersion: s.min, Schema: r.schema, Mode: s.currentMode(ctx), SQL: []string{},
	}
	attempt := s.readAttempt(ctx)
	switch {
	case r.installed != "":
		in.State = Ready.String()
	case r.available != "":
		in.State = Available.String()
	}
	in.UpdateAvailable = r.installed != "" && r.available != "" && CompareVersions(r.installed, r.available) < 0
	if in.State == Ready.String() && attempt != nil && (attempt.Action == "refused" || attempt.Action == "failed") && !in.UpdateAvailable {
		attempt = nil // an old failure of creating it: it exists now
	}
	in.LastAttempt = attempt

	switch in.State {
	case "absent":
		in.Problem = ProblemNotInstalled
		in.Reason = fmt.Sprintf("The PostgreSQL server has no %s extension installed. Install the pgvector package for your PostgreSQL version (docs/OPERATIONS.md, \"PostgreSQL extensions\").", s.name)
	case "available":
		switch {
		case in.Mode == "off":
			in.Problem, in.Reason = ProblemOff, "The setting extensions.vector is off, so DeskDB does not create the extension."
			in.SQL = createSQL(s.name, r.appRole)
		case CompareVersions(r.available, s.min) < 0:
			in.Problem = ProblemTooOld
			in.Reason = fmt.Sprintf("The server has pgvector %s; DeskDB needs %s or newer (iterative index scans, which keep filtered searches complete). Update the pgvector package.", r.available, s.min)
		case attempt != nil && attempt.Action == "refused":
			in.Problem = ProblemRefused
			in.Reason = "DeskDB's owner role may not create the extension" + errorSuffix(attempt.Error) + " A database administrator can run the SQL below once."
			in.SQL = createSQL(s.name, r.appRole)
		case attempt != nil && attempt.Action == "failed":
			in.Problem = ProblemFailed
			in.Reason = "Creating the extension failed" + errorSuffix(attempt.Error) + " The maintenance process tries again; a database administrator can also run the SQL below."
			in.SQL = createSQL(s.name, r.appRole)
		default:
			in.Problem = ProblemPending
			in.Reason = "The extension is available. The maintenance process creates it at its next run (within minutes), or a database administrator can run the SQL below."
			in.SQL = createSQL(s.name, r.appRole)
		}
	case "ready":
		switch {
		case CompareVersions(r.installed, s.min) < 0:
			in.Problem = ProblemTooOld
			in.Reason = fmt.Sprintf("pgvector %s is created, but DeskDB needs %s or newer (iterative index scans, which keep filtered searches complete).", r.installed, s.min)
			if in.UpdateAvailable && CompareVersions(r.available, s.min) >= 0 {
				in.Reason += fmt.Sprintf(" The server has %s: the maintenance process updates the extension, or run the SQL below.", r.available)
				in.SQL = []string{"ALTER EXTENSION " + s.name + " UPDATE;"}
			} else {
				in.Reason += " Update the pgvector package on the server, then run ALTER EXTENSION " + s.name + " UPDATE."
			}
		case r.schema != Schema:
			in.Problem = ProblemWrongSchema
			in.Reason = fmt.Sprintf("The extension was created in the schema %q; DeskDB uses %s. Move it with the SQL below.", r.schema, Schema)
			in.SQL = []string{"CREATE SCHEMA IF NOT EXISTS " + Schema + ";", "ALTER EXTENSION " + s.name + " SET SCHEMA " + Schema + ";",
				"GRANT USAGE ON SCHEMA " + Schema + " TO " + r.appRole + ";"}
			in.SQL = append(in.SQL, basesGrant(r.appRole)...)
		case !r.canUse:
			in.Problem = ProblemNoUsage
			in.Reason = "DeskDB's application role may not use the schema " + Schema + ". The maintenance process grants it, or run the SQL below."
			in.SQL = append([]string{"GRANT USAGE ON SCHEMA " + Schema + " TO " + r.appRole + ";"}, basesGrant(r.appRole)...)
		default:
			in.Usable = true
			if in.UpdateAvailable {
				in.SQL = []string{"ALTER EXTENSION " + s.name + " UPDATE;"}
			}
		}
	}
	return in
}

func errorSuffix(e string) string {
	if e == "" {
		return "."
	}
	return " (" + e + ")."
}
