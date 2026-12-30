package backup

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/google/uuid"
)

// baseFilters lists the deskdb tables that belong to one base and the
// condition that selects a base's rows. %B% stands for the base id and %T%
// for the ids of the base's tables. A table that is in neither this map nor
// instanceOnly makes a base-scoped backup fail, so that a new migration
// cannot add base data that snapshots would silently leave out.
var baseFilters = map[string]string{
	"bases":           "id = '%B%'",
	"tables":          "base_id = '%B%'",
	"fields":          "table_id IN (%T%)",
	"field_access":    "field_id IN (SELECT id FROM deskdb.fields WHERE table_id IN (%T%))",
	"table_access":    "table_id IN (%T%)",
	"views":           "table_id IN (%T%)",
	"form_links":      "view_id IN (SELECT id FROM deskdb.views WHERE table_id IN (%T%))",
	"view_links":      "view_id IN (SELECT id FROM deskdb.views WHERE table_id IN (%T%))",
	"links":           "field_id IN (SELECT id FROM deskdb.fields WHERE table_id IN (%T%))",
	"record_history":  "table_id IN (%T%)",
	"record_comments": "table_id IN (%T%)",
	"base_roles":      "base_id = '%B%'",
	"automations":     "base_id = '%B%'",
	"automation_runs": "automation_id IN (SELECT id FROM deskdb.automations WHERE base_id = '%B%')",
	"webhooks":        "base_id = '%B%'",
	// #79: the field conversions that run on the base's tables. A base
	// restore never loads them; it reads them to drop the half-filled column
	// and the trigger of each one, which the dump of the schema holds.
	"field_conversions": "table_id IN (%T%) AND state = 'running'",

	// The findings a person dismissed (table health). The daily samples are instance-only below.
	"health_dismissals": "table_id IN (%T%)",

	// How long a table keeps its change history (a restore over the base brings it back).
	"table_history_keep": "table_id IN (%T%)",

	// Embedding fields: which side table (in the base schema, so in the dump) holds the vectors of which field.
	"embedding_fields": "table_id IN (%T%)",

	// Summary tables: the definition of each (what it keeps of its source) and the time ranges still to be computed again.
	"summaries":     "table_id IN (%T%)",
	"summary_dirty": "summary_id IN (%T%)",

	// The summary row of each change to the base's records (kept by a restore over the base, left out of a fork, like the history it summarises).
	"changes": "base_id = '%B%'",

	// M8-P01

	// A fork gives every id in a page's document its new value, as in a view's configuration.
	"pages":         "base_id = '%B%'",
	"page_versions": "page_id IN (SELECT id FROM deskdb.pages WHERE base_id = '%B%')",

	// M8-P11
	"page_access": "page_id IN (SELECT id FROM deskdb.pages WHERE base_id = '%B%')",
}

// baseNeverLoad are the deskdb tables of baseFilters whose rows a base restore
// reads but never inserts.
var baseNeverLoad = map[string]bool{"field_conversions": true}

// instanceOnly lists the deskdb tables that a base-scoped archive leaves out
// on purpose: accounts, sessions, queues, logs and anything else that is
// about the installation rather than about one base.
var instanceOnly = map[string]bool{
	"audit_events": true, "auth_challenges": true, "automation_email_quota": true,
	"instance_flags": true, "instance_meta": true, "invitations": true, "job_schedules": true, "jobs": true,
	"memberships": true, "notification_digests": true, "notification_preferences": true,
	"notification_unsubscribes": true, "notifications": true, "outbox": true,
	"secret_keys": true, "sessions": true, "setup_tokens": true, "sso_states": true,
	"trash": true, "user_identities": true, "user_passkeys": true,
	"user_recovery_codes": true, "user_totp": true, "users": true,
	"webhook_deliveries": true, "webhook_delivery_attempts": true, "webhook_events": true,
	"workspaces": true,
	// #77 admin: instance administration.
	"instance_settings": true, "password_resets": true, "workspace_quotas": true,
	// M4 review S1: sign-ups waiting for their e-mail link.
	"pending_signups": true,
	// #79: the write log of a running field conversion is operational, not
	// base content (field_conversions is in baseFilters, see there).
	"field_conversion_dirty": true,
	// #84: the snapshots themselves are not part of a snapshot.
	"base_snapshots": true, "snapshot_settings": true, "snapshot_runs": true,
	// #86: the sealed SMTP password is instance configuration.
	"smtp_secret": true,
	// #83: backup history, sealed target credentials and the schedule position.
	"backup_runs": true, "backup_secrets": true, "backup_state": true,
	// M5-S03: the recovery key (sealed with the secret key) and the state of the kit.
	"recovery_keys": true, "recovery_kit": true,
	// M5-S04: the per-instance minute spread of the default backup schedule.
	"backup_defaults": true,
	// M5-S05: instance alerts, their notification log and the sealed channel secrets.
	"instance_alerts": true, "alert_notifications": true, "alert_channels": true, "alert_secrets": true,
	// M5-S07: the list of further backup targets (credentials sealed) and what each run did on them.
	"backup_targets": true, "backup_run_targets": true,
	// M5-S06: verification of copies, restore drills and the attachment scrub cursor.
	"backup_copy_verifications": true, "restore_drills": true, "attachment_scrub_state": true,
	// M5-S13: the audit log's anchors and pruning markers (audit_events is above).
	"audit_anchors": true, "audit_prunes": true,
	// M5-S15: the instance's signing keys (private halves sealed) and the key exchange last seen per destination.
	"signing_keys": true, "tls_seen": true,
	// M5-S12: the catalogue of WAL archiving and base backups.
	"pitr_base_backups": true, "pitr_segments": true, "pitr_objects": true, "pitr_gaps": true, "pitr_state": true,

	// M7 heavy lane: the progress of index builds, backfills and conversions.
	"heavy_jobs": true,

	// Daily samples of table sizes and growth: statistics, not part of a base backup.
	"table_stats": true,

	// Instance state: after a restore the advisor proposes again, and an
	// index the restored schema already holds is adopted when it is asked for.
	"query_shapes": true, "managed_indexes": true, "advisor_bases": true,

	// Progress of edits and deletes over a filter that run as jobs; a restore never resumes them.
	"bulk_jobs": true,

	// Conversions of tables: a restore never resumes one, and clears a block whose conversion is not here.
	"table_conversions": true,

	"api_tokens": true,

	"ai_usage": true, "ai_secret": true,

	// OAuth clients, pending requests, codes and connected apps: accounts, not base data.
	"oauth_clients": true, "oauth_requests": true, "oauth_codes": true, "oauth_connections": true,

	// The SQL setting of a base is a security decision of the instance's owners, and a lease belongs to a live connection.
	"sql_bases": true, "sql_leases": true,

	// PC01

	// Logins belong to the instance; their roles are not in a backup, so a restore makes them again without a password.
	"pg_logins": true, "pgconn_state": true,

	// PC03

	// Read connections belong to the logins above; their marks are work in progress.
	"pg_read_connections": true, "pg_read_changes": true,

	// PC04
	// Which app databases there are, next to their logins. An instance archive holds a dump of each (appdb.go).
	"app_databases": true,

	// PC05
	// Where the last backups of dropped app databases are.
	"app_database_archives": true,

	// M8-P19
	// Derived from the record history: the daily job finds them again.
	"automation_suggestions": true,
}

func baseSelect(table string, columns []string, base uuid.UUID) string {
	filter := baseFilters[table]
	tables := fmt.Sprintf("SELECT id FROM deskdb.tables WHERE base_id = '%s'", base)
	filter = strings.ReplaceAll(filter, "%T%", tables)
	filter = strings.ReplaceAll(filter, "%B%", base.String())
	return "SELECT " + quoteList(columns) + " FROM " + sqlbuilder.Ident("deskdb", table) + " WHERE " + filter
}

// deskdbTables returns the tables of the deskdb schema whose rows are
// archived, in an order that respects foreign keys, with their columns.
// schema_migrations is not archived: the migrations recreate it.
func deskdbTables(ctx context.Context, q db.Querier) ([]TableInfo, error) {
	// M7-D03: a partitioned table (the record history) is one table here;
	// its partitions are not listed, the parent's rows include theirs.
	rows, err := q.Query(ctx, `
		SELECT c.relname, c.relkind::text
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'deskdb' AND c.relkind IN ('r', 'p', 'f') AND c.relname <> 'schema_migrations'
		  AND NOT c.relispartition
		ORDER BY c.relname`)
	if err != nil {
		return nil, fmt.Errorf("backup: list deskdb tables: %w", err)
	}
	var names []string
	for rows.Next() {
		var name, kind string
		if err := rows.Scan(&name, &kind); err != nil {
			rows.Close()
			return nil, err
		}
		if kind != "r" && kind != "p" {
			rows.Close()
			return nil, unsupported("deskdb.%s is not an ordinary table (kind %s)", name, kind)
		}
		names = append(names, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	deps := map[string]map[string]bool{}
	for _, n := range names {
		deps[n] = map[string]bool{}
	}
	edges, err := q.Query(ctx, `
		SELECT c.relname, r.relname
		FROM pg_constraint k
		JOIN pg_class c ON c.oid = k.conrelid JOIN pg_class r ON r.oid = k.confrelid
		WHERE k.contype = 'f' AND c.relnamespace = 'deskdb'::regnamespace
		  AND r.relnamespace = 'deskdb'::regnamespace AND k.conrelid <> k.confrelid`)
	if err != nil {
		return nil, fmt.Errorf("backup: read deskdb foreign keys: %w", err)
	}
	for edges.Next() {
		var child, parent string
		if err := edges.Scan(&child, &parent); err != nil {
			edges.Close()
			return nil, err
		}
		if _, ok := deps[child]; ok {
			if _, ok := deps[parent]; ok {
				deps[child][parent] = true
			}
		}
	}
	edges.Close()
	if err := edges.Err(); err != nil {
		return nil, err
	}

	// Kahn's algorithm with alphabetical tie-breaking, so that the order is
	// the same every time.
	var order []string
	done := map[string]bool{}
	for len(order) < len(names) {
		var ready []string
		for _, n := range names {
			if done[n] {
				continue
			}
			ok := true
			for p := range deps[n] {
				if !done[p] {
					ok = false
				}
			}
			if ok {
				ready = append(ready, n)
			}
		}
		if len(ready) == 0 {
			var stuck []string
			for _, n := range names {
				if !done[n] {
					stuck = append(stuck, n)
				}
			}
			return nil, fmt.Errorf("backup: foreign keys between deskdb tables form a cycle (%s); the load order cannot be derived",
				strings.Join(stuck, ", "))
		}
		sort.Strings(ready)
		for _, n := range ready {
			done[n] = true
			order = append(order, n)
		}
	}

	out := make([]TableInfo, 0, len(order))
	for _, n := range order {
		cols, err := tableColumns(ctx, q, "deskdb", n)
		if err != nil {
			return nil, err
		}
		out = append(out, TableInfo{Name: n, Columns: cols})
	}
	return out, nil
}

// tableColumns returns the columns of a table that a COPY carries.
func tableColumns(ctx context.Context, q db.Querier, schema, table string) ([]string, error) {
	rows, err := q.Query(ctx, `
		SELECT a.attname FROM pg_attribute a
		WHERE a.attrelid = ($1 || '.' || $2)::regclass AND a.attnum > 0 AND NOT a.attisdropped AND a.attgenerated = ''
		ORDER BY a.attnum`, sqlbuilder.Ident(schema), sqlbuilder.Ident(table))
	if err != nil {
		return nil, fmt.Errorf("backup: read columns of %s.%s: %w", schema, table, err)
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		cols = append(cols, c)
	}
	return cols, rows.Err()
}

// ownedSequences reads the current value of every sequence owned by a column
// of the given tables (identity and serial columns).
func ownedSequences(ctx context.Context, q db.Querier, schema string, tables []string) ([]SequenceValue, error) {
	rows, err := q.Query(ctx, `
		SELECT c.relname, a.attname, quote_ident(sn.nspname) || '.' || quote_ident(s.relname)
		FROM pg_class s
		JOIN pg_namespace sn ON sn.oid = s.relnamespace
		JOIN pg_depend d ON d.objid = s.oid AND d.classid = 'pg_class'::regclass
		                AND d.refclassid = 'pg_class'::regclass AND d.deptype IN ('a', 'i')
		JOIN pg_class c ON c.oid = d.refobjid
		JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum = d.refobjsubid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE s.relkind = 'S' AND n.nspname = $1 AND c.relname = ANY($2)
		ORDER BY c.relname, a.attname`, schema, tables)
	if err != nil {
		return nil, fmt.Errorf("backup: list sequences of %s: %w", schema, err)
	}
	type owned struct{ table, column, seq string }
	var list []owned
	for rows.Next() {
		var o owned
		if err := rows.Scan(&o.table, &o.column, &o.seq); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []SequenceValue
	for _, o := range list {
		v := SequenceValue{Schema: schema, Table: o.table, Column: o.column}
		// Sequences are not versioned by the snapshot: this is the value now,
		// which is never behind the rows the snapshot sees.
		if err := q.QueryRow(ctx, "SELECT last_value, is_called FROM "+o.seq).Scan(&v.LastValue, &v.IsCalled); err != nil {
			return nil, fmt.Errorf("backup: read sequence %s: %w", o.seq, err)
		}
		out = append(out, v)
	}
	return out, nil
}
