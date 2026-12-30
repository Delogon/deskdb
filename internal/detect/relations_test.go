package detect

import (
	"encoding/csv"
	"os"
	"slices"
	"testing"
)

func relationCSV(t *testing.T, name string) map[string][]string {
	t.Helper()
	f, err := os.Open("testdata/relations_" + name + ".csv")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for i, h := range rows[0] {
		for _, r := range rows[1:] {
			out[h] = append(out[h], r[i])
		}
	}
	return out
}

func relationOf(source, target []string, number bool) (Reference, bool) {
	c := NewRelationColumn(number)
	for _, v := range source {
		c.Add(v)
	}
	m := c.Match()
	for _, v := range target {
		m.Add(v)
	}
	return m.Result()
}

// TestRelationCorpus runs every column of the corpus against every key of the
// corpus: exactly the true references are found. Free text that shares words
// with a key is not one.
func TestRelationCorpus(t *testing.T) {
	keys := map[string][]string{
		"customers.Name": relationCSV(t, "customers")["Name"],
		"people.Email":   relationCSV(t, "people")["Email"],
		"tags.Tag":       relationCSV(t, "tags")["Tag"],
	}
	want := map[string]string{
		"orders.Customer":  "customers.Name",
		"tickets.Assignee": "people.Email",
		"products.Tags":    "tags.Tag list",
	}
	got := map[string]string{}
	for _, table := range []string{"orders", "tickets", "products"} {
		for column, values := range relationCSV(t, table) {
			for key, target := range keys {
				r, ok := relationOf(values, target, false)
				if !ok {
					continue
				}
				if r.List {
					key += " list"
				}
				got[table+"."+column] += key
			}
		}
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %q, want %q", k, got[k], v)
		}
	}
}

func TestRelationThresholds(t *testing.T) {
	target := []string{"a1", "a2", "a3", "a4", "a5", "a6", "a7", "a8", "a9", "a10"}
	if r, ok := relationOf(append(slices.Clone(target[:9]), "zz"), target, false); !ok || r.Matched != 9 || !slices.Equal(r.Examples, []string{"zz"}) {
		t.Errorf("9 of 10 is a reference: %+v %v", r, ok)
	}
	if _, ok := relationOf(append(slices.Clone(target[:8]), "zz", "yy"), target, false); ok {
		t.Error("8 of 10 is not a reference")
	}
	if _, ok := relationOf(target[:4], target, false); ok {
		t.Error("four distinct values are too few")
	}
	if _, ok := relationOf([]string{"a1", "a1", "A1", "a2", "a3", "a4", "a4"}, target, false); ok {
		t.Error("repeats do not count as distinct values")
	}
	twice := append(slices.Clone(target), target...)
	if _, ok := relationOf(target, twice, false); ok {
		t.Error("a value two records share names neither")
	}
	if r, ok := relationOf([]string{"1", "2.0", "3", "4", "5.00"}, []string{"1", "2", "3", "4", "5"}, true); !ok || r.Matched != 5 {
		t.Errorf("numbers: %+v %v", r, ok)
	}
}

func TestRelationNamed(t *testing.T) {
	if !RelationNamed("Customer no", "Customers", "Number") || RelationNamed("Quantity", "Shelves", "Position") {
		t.Error("the name of a number column must point at the target")
	}
}

func TestRelationCopy(t *testing.T) {
	orders, customers := relationCSV(t, "orders"), relationCSV(t, "customers")
	city := map[string]string{}
	for i, n := range customers["Name"] {
		city[RelationKey(n)] = customers["City"][i]
	}
	count := func(column string) (Copy, bool) {
		var c CopyCount
		for i, n := range orders["Customer"] {
			c.Add(orders[column][i], city[RelationKey(n)])
		}
		return c.Result()
	}
	if c, ok := count("City"); !ok || c.Equal != 10 {
		t.Errorf("City is a copy: %+v %v", c, ok)
	}
	if _, ok := count("Note"); ok {
		t.Error("Note is not a copy")
	}
	var same CopyCount
	for range 20 {
		same.Add("open", "open")
	}
	if _, ok := same.Result(); ok {
		t.Error("a constant proves nothing")
	}
}
