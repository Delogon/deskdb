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
	var specs []starterTable
	switch template {
	case "project-tracker":
		specs = []starterTable{{"Projects", []NewField{text("Owner"), date("Due date"), text("Status")}, ""}, {"Tasks", []NewField{text("Assignee"), date("Due date"), text("Status")}, "Projects"}}
	case "crm":
		specs = []starterTable{{"Companies", []NewField{text("Website"), text("Industry")}, ""}, {"Contacts", []NewField{text("Email"), text("Phone")}, "Companies"}, {"Deals", []NewField{number("Value"), text("Stage"), date("Close date")}, "Companies"}}
	case "inventory":
		specs = []starterTable{{"Suppliers", []NewField{text("Email"), text("Phone")}, ""}, {"Items", []NewField{text("SKU"), number("Quantity"), number("Unit cost")}, "Suppliers"}}
	case "content-calendar":
		specs = []starterTable{{"Campaigns", []NewField{date("Start date"), date("End date")}, ""}, {"Content", []NewField{text("Channel"), text("Status"), date("Publish date")}, "Campaigns"}}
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
