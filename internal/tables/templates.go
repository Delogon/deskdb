package tables

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Delogon/deskdb/internal/bases"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/jackc/pgx/v5"
)

type starterTable struct {
	name   string
	fields []NewField
	link   string
}

// CreateTemplateTx installs starter schemas with no records in the base transaction.
func (s *Service) CreateTemplateTx(ctx context.Context, tx pgx.Tx, seed bases.TableSeed, template string) error {
	text := func(name string) NewField { return NewField{Name: name, Type: fieldtypes.Text} }
	date := func(name string) NewField { return NewField{Name: name, Type: fieldtypes.Date} }
	number := func(name string) NewField { return NewField{Name: name, Type: fieldtypes.Number} }
	of := func(name string, typ fieldtypes.ID) NewField { return NewField{Name: name, Type: typ} }
	// choice is a single select whose options get their ids when the field is
	// added. The page of the starter shows these fields (M8-P13).
	choice := func(name string, options ...string) NewField {
		list := make([]map[string]string, len(options))
		colors := []string{"#a3a3a3", "#3b82f6", "#22c55e", "#ef4444"}
		for i, o := range options {
			list[i] = map[string]string{"name": o, "color": colors[i%len(colors)]}
		}
		raw, _ := json.Marshal(map[string]any{"options": list})
		return NewField{Name: name, Type: fieldtypes.SingleSelect, Options: raw}
	}
	var specs []starterTable
	switch template {
	case "project-tracker":
		specs = []starterTable{{"Projects", []NewField{text("Owner"), date("Due date"), text("Status")}, ""}, {"Tasks", []NewField{of("Assignee", fieldtypes.Collaborator), date("Due date"), choice("Status", "To do", "In progress", "Done")}, "Projects"}}
	case "crm":
		specs = []starterTable{{"Companies", []NewField{text("Website"), text("Industry")}, ""}, {"Contacts", []NewField{of("Email", fieldtypes.Email), of("Phone", fieldtypes.Phone)}, "Companies"}, {"Deals", []NewField{number("Value"), choice("Stage", "Lead", "Offer", "Won", "Lost"), date("Close date")}, "Companies"}}
	case "inventory":
		specs = []starterTable{{"Suppliers", []NewField{text("Email"), text("Phone")}, ""}, {"Items", []NewField{text("SKU"), number("Quantity"), number("Unit cost")}, "Suppliers"}}
	case "content-calendar":
		specs = []starterTable{{"Campaigns", []NewField{date("Start date"), date("End date")}, ""}, {"Content", []NewField{text("Channel"), choice("Status", "Idea", "Draft", "Published"), date("Publish date")}, "Campaigns"}}
	default:
		return kernel.Invalid("Unknown base template.")
	}
	created := make(map[string]Table, len(specs))
	for _, spec := range specs {
		fields := append([]NewField{{Name: "Name", Type: fieldtypes.Text, IsPrimary: true}}, spec.fields...)
		fields = append(fields, NewField{Name: "Notes", Type: fieldtypes.LongText})
		table, err := s.createWithFieldsTx(ctx, tx, kernel.NewID(), seed.BaseID, seed.WorkspaceID, seed.SchemaName, spec.name, fields)
		if err != nil {
			return err
		}
		created[spec.name] = table
	}
	for _, spec := range specs {
		if spec.link == "" {
			continue
		}
		table := created[spec.name]
		options, err := json.Marshal(map[string]string{"targetTableId": created[spec.link].ID.String()})
		if err != nil {
			return err
		}
		if _, err := s.addFieldTx(ctx, tx, table, table.Fields, NewField{Name: spec.link, Type: fieldtypes.Link, Options: options}); err != nil {
			return fmt.Errorf("starter link: %w", err)
		}
	}
	return nil
}
