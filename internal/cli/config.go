package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Environment variables the client reads. The token is never accepted as a
// command-line flag, which would show it in the process list.
const (
	EnvURL       = "DESKDB_URL"
	EnvToken     = "DESKDB_TOKEN"
	EnvTokenFile = "DESKDB_TOKEN_FILE"
)

// Profile is what `deskdb login` saves.
type Profile struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

func (e Env) profilePath() (string, error) {
	dir := e.ConfigDir
	if dir == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("find the configuration directory: %w", err)
		}
		dir = filepath.Join(d, "deskdb")
	}
	return filepath.Join(dir, "cli.json"), nil
}

// loadProfile reads the saved profile; a missing file is an empty profile.
func (e Env) loadProfile() (Profile, error) {
	path, err := e.profilePath()
	if err != nil {
		return Profile{}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Profile{}, nil
	}
	if err != nil {
		return Profile{}, err
	}
	var p Profile
	if err := json.Unmarshal(data, &p); err != nil {
		return Profile{}, fmt.Errorf("the profile %s is not valid: %w", path, err)
	}
	return p, nil
}

// saveProfile writes the profile with mode 0600 in a directory of mode 0700.
func (e Env) saveProfile(p Profile) error {
	path, err := e.profilePath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cli-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// removeProfile deletes the saved profile and reports whether there was one.
func (e Env) removeProfile() (bool, error) {
	path, err := e.profilePath()
	if err != nil {
		return false, err
	}
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// resolveConfig returns the address and token to use: DESKDB_URL and
// DESKDB_TOKEN (or DESKDB_TOKEN_FILE) win over the saved profile, each on its
// own.
func (e Env) resolveConfig() (Profile, error) {
	p, err := e.loadProfile()
	if err != nil {
		return Profile{}, err
	}
	if v := strings.TrimSpace(e.Getenv(EnvURL)); v != "" {
		p.URL = v
	}
	tok, err := e.tokenFromEnv()
	if err != nil {
		return Profile{}, err
	}
	if tok != "" {
		p.Token = tok
	}
	if p.URL == "" || p.Token == "" {
		return Profile{}, errors.New("not signed in: run \"deskdb login\", or set DESKDB_URL and DESKDB_TOKEN")
	}
	if p.URL, err = normalizeURL(p.URL); err != nil {
		return Profile{}, err
	}
	return p, nil
}

// normalizeURL checks the address of a server and removes a trailing slash
// and a trailing /api/v1.
func normalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("%q is not a server address such as https://db.example.org", raw)
	}
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	path := strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/api/v1")
	u.Path = strings.TrimRight(path, "/")
	return u.String(), nil
}

// plainHTTPRemote is true when the address sends the token unencrypted to a
// machine that is not this one.
func plainHTTPRemote(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" {
		return false
	}
	switch h := u.Hostname(); h {
	case "localhost", "127.0.0.1", "::1":
		return false
	}
	return true
}

// tokenFromEnv reads the token of DESKDB_TOKEN, or else of the file that
// DESKDB_TOKEN_FILE names. It is empty when neither is set.
func (e Env) tokenFromEnv() (string, error) {
	if v := strings.TrimSpace(e.Getenv(EnvToken)); v != "" {
		return v, nil
	}
	f := strings.TrimSpace(e.Getenv(EnvTokenFile))
	if f == "" {
		return "", nil
	}
	data, err := os.ReadFile(f)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", EnvTokenFile, err)
	}
	return strings.TrimSpace(string(data)), nil
}
