package main

import (
	"os/exec"
	"strings"
	"testing"
)

// The client-only build exists to be small: it must not pull in the server.
func TestClientBinaryImportsNoServerPackages(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go tool")
	}
	out, err := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	allowed := map[string]bool{
		"github.com/Delogon/deskdb/cmd/deskdb-cli": true,
		"github.com/Delogon/deskdb/internal/cli":   true,
		"github.com/Delogon/deskdb/internal/api":   true, // wire types only
		"github.com/Delogon/deskdb/internal/fsx":   true, // atomic file writes, standard library only
	}
	forbidden := []string{"jackc/pgx", "danielgtaylor/huma", "chi", "prometheus", "excelize", "x/image"}
	for _, pkg := range strings.Fields(string(out)) {
		if strings.HasPrefix(pkg, "github.com/Delogon/deskdb/") && !allowed[pkg] {
			t.Errorf("the client imports the server package %s", pkg)
		}
		for _, f := range forbidden {
			if strings.Contains(pkg, f) {
				t.Errorf("the client imports %s", pkg)
			}
		}
	}
}
