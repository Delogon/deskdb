package cli

import (
	"context"
	"fmt"
	"strings"
)

// newClient builds the client for the configured server and token.
func (e Env) newClient() (*Client, Profile, error) {
	p, err := e.resolveConfig()
	if err != nil {
		return nil, p, err
	}
	if plainHTTPRemote(p.URL) {
		_, _ = fmt.Fprintln(e.Stderr, "warning: the address uses http, so the token travels unencrypted")
	}
	return NewClient(p.URL, p.Token, e.Version), p, nil
}

func cmdLogin(ctx context.Context, args []string, env Env) error {
	fs := newFlags("login")
	urlFlag := fs.String("url", "", "")
	asJSON := fs.Bool("json", false, "")
	pos, err := parseFlags(fs, args, env)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usagef("login takes no arguments; the token is read from a prompt, standard input, %s or %s", EnvToken, EnvTokenFile)
	}
	saved, _ := env.loadProfile()
	addr := strings.TrimSpace(*urlFlag)
	if addr == "" {
		addr = strings.TrimSpace(env.Getenv(EnvURL))
	}
	if addr == "" {
		def := saved.URL
		prompt := "Server address (https://db.example.org): "
		if def != "" {
			prompt = fmt.Sprintf("Server address [%s]: ", def)
		}
		_, _ = fmt.Fprint(env.Stderr, prompt)
		line, err := readLine(env.Stdin)
		if err != nil && def == "" {
			return usagef("no server address given")
		}
		addr = line
		if addr == "" {
			addr = def
		}
	}
	addr, err = normalizeURL(addr)
	if err != nil {
		return usagef("%v", err)
	}
	token, err := env.tokenFromEnv()
	if err != nil {
		return err
	}
	if token == "" {
		token, err = env.ReadSecret("API token (not shown): ")
		if err != nil || token == "" {
			return usagef("no token given")
		}
	}
	if plainHTTPRemote(addr) {
		_, _ = fmt.Fprintln(env.Stderr, "warning: the address uses http, so the token travels unencrypted")
	}
	c := NewClient(addr, token, env.Version)
	bases, err := c.allBases(ctx)
	if err != nil {
		return err
	}
	if err := env.saveProfile(Profile{URL: addr, Token: token}); err != nil {
		return fmt.Errorf("save the profile: %w", err)
	}
	if *asJSON {
		return printJSON(env.Stdout, whoamiJSON(addr, bases))
	}
	_, _ = fmt.Fprintf(env.Stdout, "Signed in to %s.\n", addr)
	printReach(env, bases)
	return nil
}

func printReach(env Env, bases []baseRef) {
	if len(bases) == 0 {
		_, _ = fmt.Fprintln(env.Stdout, "The token reaches no base.")
		return
	}
	_, _ = fmt.Fprintf(env.Stdout, "The token reaches %d base(s):\n", len(bases))
	for _, b := range bases {
		_, _ = fmt.Fprintf(env.Stdout, "  %s/%s\n", b.Workspace.Name, b.Base.Name)
	}
}

func cmdLogout(args []string, env Env) error {
	fs := newFlags("logout")
	pos, err := parseFlags(fs, args, env)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usagef("logout takes no arguments")
	}
	had, err := env.removeProfile()
	if err != nil {
		return err
	}
	if had {
		_, _ = fmt.Fprintln(env.Stdout, "Signed out: the saved profile is removed. The token itself still works until it expires or is revoked in the web app.")
	} else {
		_, _ = fmt.Fprintln(env.Stdout, "No saved profile.")
	}
	return nil
}

type whoamiOut struct {
	URL   string       `json:"url"`
	Bases []whoamiBase `json:"bases"`
}

type whoamiBase struct {
	Workspace   string `json:"workspace"`
	WorkspaceID string `json:"workspaceId"`
	Role        string `json:"role"`
	Base        string `json:"base"`
	BaseID      string `json:"baseId"`
}

func whoamiJSON(addr string, bases []baseRef) whoamiOut {
	out := whoamiOut{URL: addr, Bases: []whoamiBase{}}
	for _, b := range bases {
		out.Bases = append(out.Bases, whoamiBase{
			Workspace: b.Workspace.Name, WorkspaceID: b.Workspace.ID.String(), Role: b.Workspace.Role,
			Base: b.Base.Name, BaseID: b.Base.ID.String(),
		})
	}
	return out
}

func cmdWhoami(ctx context.Context, args []string, env Env) error {
	fs := newFlags("whoami")
	asJSON := fs.Bool("json", false, "")
	pos, err := parseFlags(fs, args, env)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usagef("whoami takes no arguments")
	}
	c, p, err := env.newClient()
	if err != nil {
		return err
	}
	bases, err := c.allBases(ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(env.Stdout, whoamiJSON(p.URL, bases))
	}
	_, _ = fmt.Fprintf(env.Stdout, "Server: %s\n", p.URL)
	printReach(env, bases)
	return nil
}
