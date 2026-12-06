package outbound

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Server-side request forgery is closed by sending every request that a user
// can aim through this package's client (ARCHITECTURE.md section 6). This
// test keeps it closed: a package that is not on the list below may not use
// net/http's default client, build its own http.Client or http.Transport, or
// dial a connection itself. A package that is on the list says why, and the
// reason is that an operator, not a user, chooses where it connects.

// connectsItself lists the directories (relative to the repository root)
// whose code may make its own connections, and why that is safe.
var connectsItself = map[string]string{
	"internal/outbound":         "the guarded client itself",
	"internal/auth":             "single sign-on providers: the operator sets the issuer and endpoints (docs/SSO.md); a user only picks one of them",
	"internal/backup/targets":   "backup targets (SFTP, WebDAV): the instance admin sets the server in the Backups section, and a backup server is often on the admin's own network, so the guard that refuses private addresses does not apply (docs/BACKUP.md)",
	"internal/tlsseen":          "sets a handshake recorder on the transports it is handed (the SDK's S3 client, WebDAV, SSO); it connects to nothing itself",
	"cmd/deskdb":                "the command line talks to the local control socket and to the server's own /healthz",
	"internal/evalagent":        "the agent evaluation harness runs in CI and on a developer's machine, not in the server: the operator sets the model endpoint (DESKDB_EVAL_ENDPOINT) and the DeskDB server under test",
	"internal/cli":              "the command-line client runs on the person's own machine and talks to the DeskDB server they name; it is not part of the server",
	"internal/testutil/bigdata": "the scale test harness, run by a developer or the nightly job against a server it started itself",
}

// Two more exceptions make their connection through a library, so no package
// of ours names a client: the SMTP server (internal/mail, set by the instance
// admin in the email settings) and the S3 backup endpoint (the AWS SDK, set by
// the instance admin in the backup settings; docs/BACKUP.md). Neither is
// something a workspace user can aim.

// forbidden are the selectors that make a connection outside the guarded client.
var forbidden = map[string][]string{
	"net/http":   {"DefaultClient", "DefaultTransport", "Client", "Transport", "Get", "Head", "Post", "PostForm"},
	"net":        {"Dial", "DialTimeout", "Dialer", "DialTCP", "DialUDP"},
	"net/smtp":   {"Dial", "SendMail", "NewClient"},
	"crypto/tls": {"Dial", "DialWithDialer", "Dialer"},
}

func TestOnlyTheGuardedClientMakesConnections(t *testing.T) {
	root := filepath.Join("..", "..")
	used := map[string]bool{}
	fset := token.NewFileSet()

	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			dir, _ := filepath.Rel(root, filepath.Dir(path))
			dir = filepath.ToSlash(dir)
			file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			// The local names of the packages this file imports.
			names := map[string]string{}
			for _, imp := range file.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				if _, ok := forbidden[p]; !ok {
					continue
				}
				name := p[strings.LastIndex(p, "/")+1:]
				if imp.Name != nil {
					name = imp.Name.Name
				}
				names[name] = p
			}
			if len(names) == 0 {
				return nil
			}
			ast.Inspect(file, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				id, ok := sel.X.(*ast.Ident)
				if !ok {
					return true
				}
				pkg, ok := names[id.Name]
				if !ok || !slices.Contains(forbidden[pkg], sel.Sel.Name) {
					return true
				}
				if _, allowed := connectsItself[dir]; allowed {
					used[dir] = true
					return true
				}
				t.Errorf("%s: %s.%s outside internal/outbound: a request a user can aim must go through outbound.Client "+
					"(if an operator, not a user, sets the target, add %q to connectsItself with the reason)",
					fset.Position(sel.Pos()), pkg, sel.Sel.Name, dir)
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	// Only what is still needed stays on the list.
	for dir := range connectsItself {
		if !used[dir] {
			t.Errorf("connectsItself lists %s, which makes no connection of its own any more: remove it", dir)
		}
	}
}

// The two features that carry a URL a user types, webhooks and automation URL
// actions, hold the guarded client and use it for every request.
func TestUserAimedPackagesHoldTheGuardedClient(t *testing.T) {
	for _, dir := range []string{"internal/webhooks", "internal/automations"} {
		found := false
		err := filepath.WalkDir(filepath.Join("..", "..", dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			for _, imp := range file.Imports {
				if p, _ := strconv.Unquote(imp.Path.Value); p == "github.com/Delogon/deskdb/internal/outbound" {
					found = true
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if !found {
			t.Errorf("%s does not use internal/outbound", dir)
		}
	}
}
