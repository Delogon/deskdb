package views

import (
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

func TestTreeNeedsAHierarchyField(t *testing.T) {
	parent := tables.Field{ID: uuid.New(), Type: fieldtypes.Link, Options: []byte(`{"hierarchy":true}`)}
	plain := tables.Field{ID: uuid.New(), Type: fieldtypes.Link, Options: []byte(`{}`)}
	text := tables.Field{ID: uuid.New(), Type: fieldtypes.Text}
	table := tables.Table{Fields: []tables.Field{parent, plain, text}}
	if err := normalizeTree(table, &treeConfig{HierarchyFieldID: parent.ID}); err != nil {
		t.Fatalf("a hierarchy field is accepted: %v", err)
	}
	for _, id := range []uuid.UUID{plain.ID, text.ID, uuid.New()} {
		if err := normalizeTree(table, &treeConfig{HierarchyFieldID: id}); err == nil {
			t.Fatalf("field %s is not a hierarchy and must be refused", id)
		}
	}
}

func TestNetworkSettings(t *testing.T) {
	select1 := tables.Field{ID: uuid.New(), Type: fieldtypes.SingleSelect}
	text := tables.Field{ID: uuid.New(), Type: fieldtypes.Text}
	table := tables.Table{Fields: []tables.Field{select1, text}}

	cfg := &networkConfig{}
	if err := normalizeNetwork(table, cfg); err != nil || cfg.Depth != 2 {
		t.Fatalf("an empty configuration defaults to depth 2: %v %d", err, cfg.Depth)
	}
	same := uuid.New()
	cfg = &networkConfig{Depth: 3, StartRecordIDs: []uuid.UUID{same, same}, ColorFieldID: &select1.ID}
	if err := normalizeNetwork(table, cfg); err != nil || len(cfg.StartRecordIDs) != 1 {
		t.Fatalf("start records are deduplicated: %v %v", err, cfg.StartRecordIDs)
	}
	for name, bad := range map[string]*networkConfig{
		"depth 4":     {Depth: 4},
		"depth -1":    {Depth: -1},
		"text colour": {ColorFieldID: &text.ID},
		"many starts": {StartRecordIDs: make([]uuid.UUID, NetworkMaxStart+1)},
	} {
		if err := normalizeNetwork(table, bad); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
}
