package fieldtypes

import (
	"testing"

	"github.com/google/uuid"
)

func TestALinkRegistersTheTableItReads(t *testing.T) {
	link, _ := registry.Get(Link)
	deps, computed := link.(Dependent)
	if !computed {
		t.Fatal("a link does not register what it reads")
	}
	target := uuid.MustParse(testTableID)
	got, err := deps.Dependencies(options(t, Link, `{"targetTableId":"`+testTableID+`","relation":"oneToMany"}`))
	if err != nil || len(got.Fields) != 0 || len(got.Tables) != 1 || got.Tables[0] != target {
		t.Fatalf("a link reads %+v (%v), want the table %s alone", got, err, target)
	}

	// A plain type registers nothing, so it has no outgoing edges.
	for _, id := range []ID{Text, LongText, Number, Checkbox, SingleSelect, MultiSelect, Date, DateTime,
		URL, Email, Phone, Rating, Collaborator, Attachment, AutoNumber, CreatedTime, LastModifiedTime,
		CreatedBy, LastModifiedBy} {
		typ, _ := registry.Get(id)
		if _, computed := typ.(Dependent); computed {
			t.Errorf("%s registers dependencies", id)
		}
	}
}
