package tables

import (
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
)

// Links a record has no room for are counted, so that the preview calls the
// row lossy.
func TestResolveCountsLinksWithoutRoom(t *testing.T) {
	r := &relationResolver{spec: relationSpec{Separated: true}, ids: map[string]uuid.UUID{}}
	var names []string
	for i := range fieldtypes.MaxLinksPerRecord + 2 {
		name := "name " + strconv.Itoa(i)
		names = append(names, name)
		r.ids[r.keyOf(name)] = uuid.New()
	}
	names = append(names, names[0]) // twice the same is one link
	if ids, missing := r.resolve(strings.Join(names, ", ")); len(ids) != fieldtypes.MaxLinksPerRecord || missing != 2 {
		t.Errorf("%d links and %d missing, want %d and 2", len(ids), missing, fieldtypes.MaxLinksPerRecord)
	}
	if ids, missing := r.resolve(strings.Join(names[:fieldtypes.MaxLinksPerRecord], ", ")); len(ids) != fieldtypes.MaxLinksPerRecord || missing != 0 {
		t.Errorf("%d links and %d missing, want all and 0", len(ids), missing)
	}
}
