package blocks

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// A block reads through its pages.DataRequest, which applies the rights of
// the person who looks. A block that could reach the database or a service
// would have to do that itself, and one of them would forget. So a block
// imports nothing that can read: extend this list only by packages that hold
// no data and open no door to it.
func TestBlocksCannotReadBehindTheRequest(t *testing.T) {
	const own = "github.com/Delogon/deskdb/internal/"
	allowed := map[string]bool{
		own + "pages": true, own + "api": true, own + "fieldtypes": true, own + "kernel": true,
		"github.com/google/uuid": true,
	}
	doors := map[string]bool{"net/http": true, "database/sql": true, "os": true, "os/exec": true, "unsafe": true, "reflect": true, "net": true}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no files: %v", err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range parsed.Imports {
			path, _ := strconv.Unquote(spec.Path.Value)
			standard := !strings.Contains(strings.Split(path, "/")[0], ".")
			if doors[path] || (!standard && !allowed[path]) {
				t.Errorf("%s imports %s: a block reads only through its pages.DataRequest", file, path)
			}
		}
	}
}
