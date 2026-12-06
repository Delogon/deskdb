package app

// M7-D12: embedding fields (internal/embeddings, contracts section 9). A text
// field can be made searchable by meaning; its vectors live in a side table of
// the base schema, made by a backfill in the heavy lane and kept current by an
// outbox consumer. docs/guide/search-by-meaning.md describes it.

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/ai"
	"github.com/Delogon/deskdb/internal/embeddings"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

// embeddingsService is the type of App.Embeddings.
type embeddingsService = embeddings.Service

// wireEmbeddings builds the service, its job kinds and its health source. The
// AI layer is built after it and asked for when needed.
func (a *App) wireEmbeddings(opts Options) error {
	embeddings.DefineSettings(a.Settings, a.cfg.Profile)
	svc, err := embeddings.New(embeddings.Options{
		Pool: opts.Pool, Tables: a.Tables, Records: a.Records, Authz: a.Authz, Settings: a.Settings,
		Queue: a.Jobs, Heavy: a.Heavy, Advisor: a.Advisor, VectorReady: a.PgExt.VectorReady,
		AI:      func() *ai.Service { return a.AI },
		Profile: a.cfg.Profile, Log: a.log.With("module", "embeddings"),
	})
	if err != nil {
		return err
	}
	a.Embeddings = svc
	tablehealth.Register(svc.Source())
	// The counter of the extensions page's finding reads deskdb.embedding_fields itself.
	return nil
}

// startEmbeddings subscribes the outbox consumer that keeps vectors current.
func (a *App) startEmbeddings() {
	a.unsubscribe = append(a.unsubscribe, a.Relay.SubscribeDurable(a.Embeddings.Collect))
}

func (a *App) registerEmbeddings(s *httpx.Server) { a.Embeddings.Register(s) }

// EmbeddingsRestoreHook is what a backup engine's OnSideTablesSkipped is set
// to: a restore onto a server without pgvector pauses the embedding fields
// whose side tables it left out.
func EmbeddingsRestoreHook(ctx context.Context, tx pgx.Tx, schema string, tables []string) error {
	return embeddings.PauseSkipped(ctx, tx, schema, tables)
}
