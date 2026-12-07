package detect

import (
	"slices"
	"testing"
)

func TestPersonalShapes(t *testing.T) {
	cases := []struct {
		name   string
		values []string
		want   string
	}{
		{"ssn", []string{"123-45-6789", "219-09-9999", "078-05-1120"}, PersonalNationalID},
		{"nino", []string{"AB 12 34 56 C", "JG103759A"}, PersonalNationalID},
		{"ahv", []string{"756.1234.5678.97"}, PersonalNationalID},
		{"german tax id", []string{"86095742719", "65929970489"}, PersonalNationalID},
		{"a bare number run is no phone", []string{"1234567", "7654321", "1112223"}, ""},
		{"dates are no phones", []string{"2025-02-03", "2024-11-30"}, ""},
		{"street", []string{"Hauptstraße 12", "Lindenweg 3a", "12 Main Street"}, PersonalAddress},
		{"room is no address", []string{"Room 12", "Level 3", "Hall 2"}, ""},
		{"postcode and town", []string{"10115 Berlin", "80331 München"}, PersonalAddress},
	}
	for _, c := range cases {
		if got := PersonalByContent(c.values); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestPersonalByName(t *testing.T) {
	cases := map[string]string{
		"Email": PersonalEmail, "E-Mail": PersonalEmail, "Telefonnummer": PersonalPhone, "Geburtsdatum": PersonalBirthdate,
		"date_of_birth": PersonalBirthdate, "Vorname": PersonalName, "firstName": PersonalName, "Straße": PersonalAddress,
		"Gehalt": PersonalSensitive, "Steuer-ID": PersonalNationalID, "Product": "", "Quantity": "", "Name": personalNameAlone,
	}
	for name, want := range cases {
		if got := PersonalByName(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
	// A bare "Name" counts only next to other personal columns.
	hits := PersonalColumns([]PersonalColumn{{Name: "Name"}, {Name: "Price"}})
	if hits[0].Kind != "" {
		t.Errorf("a lone Name column: %+v", hits[0])
	}
	hits = PersonalColumns([]PersonalColumn{{Name: "Name"}, {Name: "E-Mail"}})
	if hits[0].Kind != PersonalName {
		t.Errorf("a Name next to an e-mail column: %+v", hits[0])
	}
}

func TestResolveParents(t *testing.T) {
	keys := []string{"a", "b", "c", "d", "e"}
	parents := []string{"", "A", "b", "x", "e"}
	res := ResolveParents(5, func(i int) string { return keys[i] }, func(i int) string { return parents[i] })
	if !slices.Equal(res.Parent, []int{-1, 0, 1, -1, -1}) || res.Missing != 1 || res.Roots != 2 || res.Depth != 2 || res.Loop != nil {
		t.Fatalf("%+v", res)
	}
	parents = []string{"c", "a", "b", "", ""}
	res = ResolveParents(5, func(i int) string { return keys[i] }, func(i int) string { return parents[i] })
	if len(res.Loop) != 4 || res.Loop[0] != res.Loop[3] {
		t.Fatalf("a loop of three: %+v", res.Loop)
	}
}
