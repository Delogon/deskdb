package settings

import (
	"context"
	"testing"

	"github.com/Delogon/deskdb/internal/testutil"
)

func TestStateIsKeptBesideTheSettingsAndNotShownAsOne(t *testing.T) {
	ctx := context.Background()
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	type state struct {
		N int `json:"n"`
	}
	var got state
	if found, err := ReadState(ctx, pool, "test.state.x", &got); err != nil || found {
		t.Fatalf("nothing stored: found %v, err %v", found, err)
	}
	for _, n := range []int{1, 2} {
		if err := WriteState(ctx, pool, "test.state.x", state{N: n}); err != nil {
			t.Fatal(err)
		}
	}
	if found, err := ReadState(ctx, pool, "test.state.x", &got); err != nil || !found || got.N != 2 {
		t.Fatalf("stored: found %v, %+v, err %v", found, got, err)
	}
	// State that does not decode counts as none.
	var wrong []string
	if found, err := ReadState(ctx, pool, "test.state.x", &wrong); err != nil || found {
		t.Fatalf("undecodable: found %v, err %v", found, err)
	}

	st := New(pool, nil)
	st.Define(Def{Key: "test.flag", Kind: KindBool, Default: false})
	all, err := st.All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range all {
		if v.Key == "test.state.x" {
			t.Fatal("the state is listed as a setting")
		}
	}
	if _, ok, err := st.ChangedAt(ctx, "test.flag"); err != nil || ok {
		t.Fatalf("a default has no change time: ok %v, err %v", ok, err)
	}
	if err := st.Update(ctx, testutil.NewUser(t, pool, "a@example.org", "A").ID, map[string]any{"test.flag": true}); err != nil {
		t.Fatal(err)
	}
	if at, ok, err := st.ChangedAt(ctx, "test.flag"); err != nil || !ok || at.IsZero() {
		t.Fatalf("a stored value has a change time: %v %v %v", at, ok, err)
	}
}
