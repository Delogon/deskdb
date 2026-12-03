package records

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

// attachDerived projects values through links. Loading only the requested
// target derived field allows chains across tables without recursively reading
// unrelated lookups; the dependency graph prevents cycles.
func (s *Service) attachDerived(ctx context.Context, q db.Querier, t tables.Table, records []api.Record, wanted uuid.UUID) error {
	if len(records) == 0 {
		return nil
	}
	for _, field := range t.Fields {
		if field.Type != fieldtypes.Lookup || (wanted != uuid.Nil && wanted != field.ID) {
			continue
		}
		var cfg fieldtypes.LookupOptions
		if err := json.Unmarshal(field.Options, &cfg); err != nil {
			return err
		}
		projected, err := s.projectLinkedValues(ctx, q, t, records, cfg.LinkFieldID, cfg.TargetFieldID)
		if err != nil {
			return err
		}
		for _, record := range records {
			values := projected[record.ID]
			var result any
			switch cfg.Mode {
			case "count":
				result = len(values)
			case "first":
				if len(values) > 0 {
					result = values[0]
				}
			case "last":
				if len(values) > 0 {
					result = values[len(values)-1]
				}
			case "join":
				parts := make([]string, 0, len(values))
				for _, value := range values {
					if value == nil {
						continue
					}
					if str, ok := value.(string); ok {
						parts = append(parts, str)
					} else {
						raw, err := json.Marshal(value)
						if err != nil {
							return err
						}
						parts = append(parts, string(raw))
					}
				}
				if len(parts) > 0 {
					result = strings.Join(parts, ", ")
				}
			}
			if result != nil {
				record.Values[field.ID.String()] = result
			}
		}
	}
	return nil
}

// projectLinkedValues is the shared derived-field read seam: it supplies each
// source record's ordered target values, preserving nulls for the reducer.
// SQL reads and normal type decoders are shared with ordinary record reads.
func (s *Service) projectLinkedValues(ctx context.Context, q db.Querier, t tables.Table, records []api.Record, linkID, targetFieldID uuid.UUID) (map[uuid.UUID][]any, error) {
	link, ok := t.Field(linkID)
	if !ok {
		return nil, fmt.Errorf("records: derived field link is missing")
	}
	linkCfg, err := tables.LinkConfig(link)
	if err != nil {
		return nil, err
	}
	tx, ok := q.(pgx.Tx)
	if !ok {
		return nil, fmt.Errorf("records: derived projection requires a transaction")
	}
	target, err := s.tables.LoadWithSchemaLock(ctx, tx, linkCfg.TargetTableID)
	if err != nil {
		return nil, err
	}
	var ids []uuid.UUID
	seen := make(map[uuid.UUID]bool)
	for _, record := range records {
		for _, id := range recordLinkIDs(record, linkID) {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	linked, err := s.loadDerived(ctx, q, target, ids, targetFieldID)
	if err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]api.Record, len(linked))
	for _, record := range linked {
		byID[record.ID] = record
	}
	result := make(map[uuid.UUID][]any, len(records))
	for _, record := range records {
		for _, id := range recordLinkIDs(record, linkID) {
			if row, ok := byID[id]; ok {
				result[record.ID] = append(result[record.ID], row.Values[targetFieldID.String()])
			}
		}
	}
	return result, nil
}

func recordLinkIDs(record api.Record, fieldID uuid.UUID) []uuid.UUID {
	var ids []uuid.UUID
	if values, ok := record.Values[fieldID.String()].([]string); ok {
		for _, value := range values {
			if id, err := uuid.Parse(value); err == nil {
				ids = append(ids, id)
			}
		}
	}
	return ids
}
