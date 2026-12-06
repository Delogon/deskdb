package pgext

import (
	"context"
	"errors"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

// FindingVectorMissing is the table health finding for a table that has
// embedding fields while pgvector cannot be used.
const FindingVectorMissing = "extensions.vector_missing"

// HealthSource adds one finding to a table's health: it has fields that are
// searchable by meaning, but the extension is gone (a restore onto a server
// without it, or a server that was moved). The fields are paused, text search
// still works, nothing else changes.
type HealthSource struct {
	// Svc tells whether the extension can be used.
	Svc *Service
	// EmbeddingFields counts the embedding fields of a table. Nil reads
	// deskdb.embedding_fields (M7-D12) where that table exists.
	EmbeddingFields func(ctx context.Context, db DB, tableID string) (int, error)
	// DB is read by the default EmbeddingFields.
	DB DB
}

// Kind is the area of the finding kinds.
func (HealthSource) Kind() string { return "extensions" }

// Findings looks at one table. Cheap: with the extension usable (the usual
// case) it answers from the cache and asks nothing.
func (h HealthSource) Findings(ctx context.Context, s tablehealth.Snapshot) []tablehealth.Finding {
	if h.Svc == nil || h.Svc.VectorReady() {
		return nil
	}
	count := h.EmbeddingFields
	if count == nil {
		count = defaultEmbeddingFields
	}
	n, err := count(ctx, h.DB, s.Table.ID.String())
	if err != nil || n == 0 {
		return nil
	}
	evidence := map[string]any{"embeddingFields": n}
	if in, err := h.Svc.Info(ctx); err == nil {
		evidence["extension"] = in.Name
		evidence["state"] = in.State
		evidence["reason"] = in.Problem
	}
	return []tablehealth.Finding{{
		Kind: FindingVectorMissing, Severity: tablehealth.Attention,
		BaseID: s.Table.BaseID, TableID: s.Table.ID,
		Evidence: evidence,
	}}
}

// Apply: the finding has no action; the fix is on the Extensions page.
func (HealthSource) Apply(context.Context, auth.Actor, tablehealth.Finding) error {
	return errors.New("pgext: this finding has no action; see the Extensions page of the admin panel")
}

// defaultEmbeddingFields counts the table's embedding fields. Before D12's
// table exists (or when its layout differs) it counts none.
func defaultEmbeddingFields(ctx context.Context, db DB, tableID string) (int, error) {
	if db == nil {
		return 0, nil
	}
	var exists bool
	if err := db.QueryRow(ctx, `SELECT to_regclass('deskdb.embedding_fields') IS NOT NULL`).Scan(&exists); err != nil || !exists {
		return 0, err
	}
	var n int
	err := db.QueryRow(ctx, `SELECT count(*) FROM deskdb.embedding_fields WHERE table_id = $1::uuid`, tableID).Scan(&n)
	return n, err
}
