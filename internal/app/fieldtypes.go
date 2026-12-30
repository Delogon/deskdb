package app

// M8-P18: field type suggestions and the conversions they start.

import (
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/detect/health"
	"github.com/Delogon/deskdb/internal/transfer"
)

func (a *App) wireFieldTypes(pool *pgxpool.Pool) {
	reader := transfer.FieldTypeReader{}
	a.Tables.SetFieldTypeReader(reader)
	health.RegisterFieldTypes(pool, reader)
}
