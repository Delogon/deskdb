package naming

import (
	"regexp"
	"testing"
)

func TestStorageNamesAreIds(t *testing.T) {
	table, column := regexp.MustCompile(`^t_[0-9a-f]{16}$`), regexp.MustCompile(`^f_[0-9a-f]{16}$`)
	seen := map[string]bool{}
	for range 200 {
		tn, cn := TableName(), ColumnName()
		if !table.MatchString(tn) || !column.MatchString(cn) {
			t.Fatalf("not an id name: %q %q", tn, cn)
		}
		if !IsStorageName(tn) || !IsStorageName(cn) {
			t.Fatalf("IsStorageName rejects %q or %q", tn, cn)
		}
		if seen[tn] || seen[cn] {
			t.Fatal("a storage name repeats")
		}
		seen[tn], seen[cn] = true, true
	}
}

func TestIsStorageName(t *testing.T) {
	for name, want := range map[string]bool{
		"t_0123456789abcdef": true, "f_0123456789abcdef": true,
		"t_0123456789ABCDEF": false, "t_0123456789abcde": false, "x_0123456789abcdef": false,
		"first_name": false, "created_at": false, "id": false, "": false, "t_0123456789abcdeg": false,
	} {
		if got := IsStorageName(name); got != want {
			t.Errorf("IsStorageName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestClean(t *testing.T) {
	if got, err := Clean("  Layoffs 2027 "); err != nil || got != "Layoffs 2027" {
		t.Fatalf("Clean = %q, %v", got, err)
	}
	for _, bad := range []string{"", "   ", "a\x00b"} {
		if _, err := Clean(bad); err == nil {
			t.Errorf("Clean(%q) succeeded", bad)
		}
	}
}
