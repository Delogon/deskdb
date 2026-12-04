package db

import (
	"strings"
	"testing"
	"testing/fstest"
)

func files(names ...string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for _, n := range names {
		fsys[n] = &fstest.MapFile{Data: []byte("-- " + n)}
	}
	return fsys
}

func TestLoadOrdersNumericallyAndAcceptsGaps(t *testing.T) {
	m, err := load(files("0010_b.sql", "0002_a.sql", "0022_c.sql", "notes.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for _, mig := range m.All() {
		got = append(got, mig.Version)
	}
	if len(got) != 3 || got[0] != 2 || got[1] != 10 || got[2] != 22 {
		t.Fatalf("versions %v", got)
	}
}

func TestLoadRefusesBadNamesAndDuplicates(t *testing.T) {
	cases := map[string]fstest.MapFS{
		"duplicate":      files("0010_a.sql", "0010_b.sql"),
		"duplicate form": files("10_a.sql", "0010_b.sql"),
		"no separator":   files("0010.sql"),
		"not a number":   files("abc_x.sql"),
		"zero":           files("0000_x.sql"),
		"empty":          files("readme.md"),
	}
	for name, fsys := range cases {
		if _, err := load(fsys); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestLoadChecksumFollowsContent(t *testing.T) {
	a, _ := load(fstest.MapFS{"0001_x.sql": {Data: []byte("a")}})
	b, _ := load(fstest.MapFS{"0001_x.sql": {Data: []byte("b")}})
	if a.All()[0].Checksum == b.All()[0].Checksum {
		t.Fatal("different files, same checksum")
	}
}

func TestUpToKeepsTheEarlierMigrations(t *testing.T) {
	m, err := load(files("0001_a.sql", "0005_b.sql", "0009_c.sql"))
	if err != nil {
		t.Fatal(err)
	}
	up := m.UpTo(5)
	if n := len(up.All()); n != 2 || !strings.HasPrefix(up.All()[1].Name, "0005") {
		t.Fatalf("UpTo(5) = %v", up.All())
	}
}
