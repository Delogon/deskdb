package views

import (
	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// Limits of a network view's settings. The picture itself is capped at 500
// nodes by the web app; the start set stays small so that the view never
// starts from "everything".
const (
	// NetworkMaxStart is the most start records a network view names.
	NetworkMaxStart = 20
	// NetworkMaxLinkFields is the most link fields a network view names.
	NetworkMaxLinkFields = 50
	// NetworkMaxDepth is the deepest neighbourhood a network view shows.
	NetworkMaxDepth = 3
)

// networkConfig is the configuration of a network view (M7-D11).
type networkConfig struct {
	// StartRecordIDs are the records of this table the picture starts from.
	// Empty means the records that match the view's own filter, at most
	// NetworkMaxStart of them; a view with neither shows nothing.
	StartRecordIDs []uuid.UUID `json:"startRecordIds,omitempty"`
	// LinkFieldIDs are the link fields to follow, of any table of the base.
	// Empty means every link field the viewer may see.
	LinkFieldIDs []uuid.UUID `json:"linkFieldIds,omitempty"`
	// Depth is how many links away from the start the picture reaches (1 to 3).
	Depth int `json:"depth,omitempty"`
	// ColorFieldID is a single select field of this table; its options colour
	// the nodes of this table. Empty: one colour per table.
	ColorFieldID *uuid.UUID `json:"colorFieldId,omitempty"`
}

// normalizeNetwork checks a network view's settings against the table's fields.
func normalizeNetwork(t tables.Table, cfg *networkConfig) error {
	if len(cfg.StartRecordIDs) > NetworkMaxStart {
		return kernel.Invalid("A network view starts from at most 20 records. Use the view's filter to pick a set.")
	}
	if len(cfg.LinkFieldIDs) > NetworkMaxLinkFields {
		return kernel.Invalid("A network view follows at most 50 link fields.")
	}
	cfg.StartRecordIDs = uniqueIDs(cfg.StartRecordIDs)
	cfg.LinkFieldIDs = uniqueIDs(cfg.LinkFieldIDs)
	if cfg.Depth == 0 {
		cfg.Depth = 2
	}
	if cfg.Depth < 1 || cfg.Depth > NetworkMaxDepth {
		return kernel.Invalid("A network view reaches 1 to 3 links from its start.")
	}
	if id := cfg.ColorFieldID; id != nil {
		ok := false
		for _, f := range t.Fields {
			if f.ID == *id && f.Type == fieldtypes.SingleSelect {
				ok = true
			}
		}
		if !ok {
			return kernel.Invalid("Choose a single select field of this table to colour the network by.")
		}
	}
	return nil
}

func uniqueIDs(ids []uuid.UUID) []uuid.UUID {
	seen := make(map[uuid.UUID]bool, len(ids))
	out := ids[:0:0]
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}
