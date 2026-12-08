package integration

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/tables"
)

// VisibilityMany answers what Visibility answers, for every user and table of
// a base with hidden tables and fields, in a few queries.
func TestVisibilityManyAgreesWithVisibility(t *testing.T) {
	h := newHRBase(t)
	ctx := context.Background()
	svc := h.s.app.Tables

	var asked []tables.Follower
	users := map[string]uuid.UUID{}
	for email := range map[string]bool{"hr-admin@example.org": true, "hr-editor@example.org": true,
		"hr-commenter@example.org": true, "hr-viewer@example.org": true} {
		var id uuid.UUID
		if err := h.s.pool.QueryRow(ctx, `SELECT id FROM deskdb.users WHERE email = $1`, email).Scan(&id); err != nil {
			t.Fatalf("user %s: %v", email, err)
		}
		users[email] = id
	}
	gone := uuid.New()
	for _, user := range users {
		for _, table := range []uuid.UUID{h.people.ID, h.teams.ID, h.secret.ID, gone} {
			asked = append(asked, tables.Follower{UserID: user, TableID: table})
		}
	}
	// A user who is no member sees nothing.
	asked = append(asked, tables.Follower{UserID: uuid.New(), TableID: h.people.ID})

	got, err := svc.VisibilityMany(ctx, h.s.pool, asked)
	if err != nil {
		t.Fatalf("VisibilityMany: %v", err)
	}
	hidden := 0
	for _, f := range asked {
		want, err := svc.Visibility(ctx, h.s.pool, f.UserID, f.TableID)
		if err != nil {
			t.Fatalf("Visibility: %v", err)
		}
		v := got[f]
		if v.Table != want.Table || v.LabelVisible() != want.LabelVisible() || v.Narrows() != want.Narrows() {
			t.Errorf("%+v: many = %+v, single = %+v", f, v, want)
		}
		for _, field := range []uuid.UUID{h.name.ID, h.salary.ID, h.email.ID, h.bonus.ID} {
			if v.Field(field) != want.Field(field) || v.Writable(field) != want.Writable(field) {
				t.Errorf("%+v field %s: many and single differ", f, field)
			}
		}
		if !want.Table {
			hidden++
		}
	}
	if hidden == 0 || hidden == len(asked) {
		t.Fatalf("the fixture hides %d of %d answers; it should hide some and show some", hidden, len(asked))
	}
	if empty, err := svc.VisibilityMany(ctx, h.s.pool, nil); err != nil || len(empty) != 0 {
		t.Fatalf("nothing asked: %v %v", empty, err)
	}
}
