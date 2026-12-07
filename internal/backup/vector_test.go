package backup

import (
	"slices"
	"strings"
	"testing"
)

// A table of contents as pg_restore --list prints it for an instance dump
// with pgvector and one side table (review C1).
const vectorTOC = `;
; Archive created at 2026-12-07 07:07:52 UTC
;
; Selected TOC Entries:
;
8; 2615 6581290 SCHEMA - b_1 deskdb_owner
7; 2615 6581188 SCHEMA - deskdb_ext deskdb_owner
2; 3079 6581189 EXTENSION - vector
3473; 0 0 COMMENT - EXTENSION vector
3474; 0 0 ACL - SCHEMA deskdb_ext deskdb_owner
218; 1259 6581291 TABLE b_1 t_ab12 deskdb_bases
219; 1259 6581292 TABLE b_1 t_ab12__emb_1 deskdb_bases
3466; 0 6581291 TABLE DATA b_1 t_ab12 deskdb_bases
3467; 0 6581292 TABLE DATA b_1 t_ab12__emb_1 deskdb_bases
3300; 2606 6581293 CONSTRAINT b_1 t_ab12__emb_1 t_ab12__emb_1_pkey deskdb_bases
3301; 1259 6581294 INDEX b_1 t_ab12__emb_1_vec_idx deskdb_bases
`

func commented(list string) []string {
	var out []string
	for _, line := range strings.Split(list, "\n") {
		if strings.HasPrefix(line, "; (") {
			f := strings.Fields(line[strings.Index(line, ")")+1:])
			out = append(out, f[3]+" "+strings.Join(f[4:], " "))
		}
	}
	return out
}

func TestFilterVectorListAlwaysLeavesPgvectorItselfOut(t *testing.T) {
	if !listUsesVector(vectorTOC) {
		t.Fatal("listUsesVector = false")
	}
	kept, changed, skipped := filterVectorList(vectorTOC, false)
	if !changed || len(skipped) != 0 {
		t.Fatalf("changed %v, skipped %v", changed, skipped)
	}
	want := []string{"SCHEMA - deskdb_ext deskdb_owner", "EXTENSION - vector", "COMMENT - EXTENSION vector", "ACL - SCHEMA deskdb_ext deskdb_owner"}
	if got := commented(kept); !slices.Equal(got, want) {
		t.Fatalf("commented out %q, want %q", got, want)
	}
	// Everything else, side tables included, stays as it was.
	for _, keep := range []string{"SCHEMA - b_1", "TABLE b_1 t_ab12__emb_1", "TABLE DATA b_1 t_ab12__emb_1", "INDEX b_1 t_ab12__emb_1_vec_idx"} {
		if !strings.Contains(kept, "\n"+lineOf(vectorTOC, keep)) {
			t.Errorf("%q was changed", keep)
		}
	}
}

func TestFilterVectorListWithoutPgvectorLeavesTheSideTablesOut(t *testing.T) {
	kept, changed, skipped := filterVectorList(vectorTOC, true)
	if !changed || !slices.Equal(skipped, []string{"b_1.t_ab12__emb_1"}) {
		t.Fatalf("changed %v, skipped %v", changed, skipped)
	}
	got := commented(kept)
	for _, want := range []string{"TABLE b_1 t_ab12__emb_1 deskdb_bases", "TABLE DATA b_1 t_ab12__emb_1 deskdb_bases",
		"CONSTRAINT b_1 t_ab12__emb_1 t_ab12__emb_1_pkey deskdb_bases", "INDEX b_1 t_ab12__emb_1_vec_idx deskdb_bases", "EXTENSION - vector"} {
		if !slices.Contains(got, want) {
			t.Errorf("%q is not commented out: %q", want, got)
		}
	}
	if slices.Contains(got, "TABLE b_1 t_ab12 deskdb_bases") || slices.Contains(got, "SCHEMA - b_1 deskdb_owner") {
		t.Fatalf("the base table or schema was left out: %q", got)
	}
}

func TestFilterVectorListWithoutVectorChangesNothing(t *testing.T) {
	plain := "8; 2615 1 SCHEMA - b_1 deskdb_owner\n218; 1259 2 TABLE b_1 t_ab12 deskdb_bases\n3; 0 0 COMMENT - EXTENSION plpgsql \n"
	if listUsesVector(plain) {
		t.Fatal("listUsesVector = true")
	}
	if kept, changed, skipped := filterVectorList(plain, true); changed || kept != plain || skipped != nil {
		t.Fatalf("changed %v, skipped %v:\n%s", changed, skipped, kept)
	}
}

// lineOf returns the line of list that holds s.
func lineOf(list, s string) string {
	for _, line := range strings.Split(list, "\n") {
		if strings.Contains(line, s) {
			return line
		}
	}
	return "\x00missing"
}
