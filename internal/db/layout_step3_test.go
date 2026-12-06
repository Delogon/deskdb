package db

import "testing"

func TestLayoutStep3Names(t *testing.T) {
	const table = "t_0123456789abcdef"
	base := derivedName(table, "f_fedcba9876543210", "seq")
	if base != "t_0123456789abcdef_f_fedcba9876543210_seq" {
		t.Fatalf("derived name %s", base)
	}
	if long := derivedName(table, "_0123456789abcdef0123456789abcdef_with_more", "not_null"); len(long) > maxDerivedName {
		t.Fatalf("derived name of %d bytes", len(long))
	}
	for name, want := range map[string]bool{
		base: true, base + "1": true, base + "12": true,
		base + "x": false, base[:len(base)-1]: false, "layoffs_2027_case_no_seq": false,
	} {
		if got := hasDerivedForm(name, base); got != want {
			t.Errorf("hasDerivedForm(%q) = %v", name, got)
		}
	}
	if got := pickName("a_key", map[string]bool{"a_key": true}, map[string]bool{"a_key1": true}); got != "a_key2" {
		t.Errorf("pickName = %s", got)
	}
	for name, want := range map[string]bool{
		"db_uniq_0123456789abcdef0123456789abcdef": true, "di_0123456789ab": true, "di_0123456789ab_ccnew": true,
		"db_uniq_0123456789abcdef0123456789abcdef_ccold1": true, "touch_updated": true, "conv_0123456789abcdef0123456789abcdef": true,
		"di_layoffs": false, "layoffs_2027_idx": false, "touch_updated_x": false,
	} {
		if got := deskdbChosenName.MatchString(name); got != want {
			t.Errorf("deskdbChosenName(%q) = %v", name, got)
		}
	}
}
