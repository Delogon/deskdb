package targets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

// WebDAVConfig describes a WebDAV collection (a folder), as Nextcloud, a NAS
// or any WebDAV server offers it.
type WebDAVConfig struct {
	// URL is the collection that holds the archives, such as
	// https://cloud.example.org/remote.php/dav/files/alice/deskdb. It is
	// created on first use. With a password it must be https, except on the
	// loopback address.
	URL      string
	User     string
	Password string
}

// WebDAV keeps archives in a WebDAV collection. It speaks only what it needs
// (PUT, GET, DELETE, PROPFIND, MKCOL, MOVE) with the standard library. An
// archive is sent with PUT, as a chunked body, to a temporary name, read back
// to compare size and checksum, and moved to its name with Overwrite: F, so
// the server must accept chunked request bodies (Nextcloud, Apache mod_dav
// and nginx with its dav-ext module do; nginx's own dav module needs
// "chunked_transfer_encoding" support).
type WebDAV struct {
	cfg    WebDAVConfig
	base   *url.URL
	client *http.Client
}

func parseWebDAVURL(raw string, hasPassword bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !u.IsAbs() || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("must be an HTTP or HTTPS URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("must not hold credentials, a query or a fragment: enter the user and password in their own fields")
	}
	if u.Scheme == "http" && hasPassword {
		if ip := net.ParseIP(u.Hostname()); (ip == nil || !ip.IsLoopback()) && u.Hostname() != "localhost" {
			return nil, errors.New("must be https: the password would be sent without encryption")
		}
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u, nil
}

// NewWebDAV checks the configuration. It does not connect.
func NewWebDAV(cfg WebDAVConfig) (*WebDAV, error) {
	u, err := parseWebDAVURL(cfg.URL, cfg.Password != "")
	if err != nil {
		return nil, fmt.Errorf("targets: WebDAV URL %s", err)
	}
	return &WebDAV{cfg: cfg, base: u, client: &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			TLSHandshakeTimeout:   20 * time.Second,
			ResponseHeaderTimeout: 10 * time.Minute, // the server may verify a large body before it answers
			ExpectContinueTimeout: time.Second,
			MaxIdleConnsPerHost:   2,
			IdleConnTimeout:       30 * time.Second,
		},
		// A redirect cannot be followed with a streamed body, and one that
		// leaves the host would take the password along.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// Kind implements Target.
func (w *WebDAV) Kind() string { return KindWebDAV }

func (w *WebDAV) urlOf(name string) *url.URL {
	if name == "" {
		return w.base
	}
	return w.base.JoinPath(name)
}

// Location implements Target.
func (w *WebDAV) Location(name string) string { return strings.TrimRight(w.urlOf(name).String(), "/") }

// statusError turns an unexpected response into a message an admin can act on.
func (w *WebDAV) statusError(method string, u *url.URL, resp *http.Response) error {
	hint := ""
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		hint = " (check the user and password)"
	case http.StatusForbidden:
		hint = " (the user may not write here)"
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		hint = " (redirected to " + resp.Header.Get("Location") + ": enter the final URL)"
	case http.StatusInsufficientStorage:
		hint = " (the server is out of space)"
	}
	return fmt.Errorf("targets: WebDAV %s %s: %s%s", method, strings.TrimRight(u.String(), "/"), resp.Status, hint)
}

func (w *WebDAV) newRequest(ctx context.Context, method string, u *url.URL, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	if w.cfg.User != "" || w.cfg.Password != "" {
		req.SetBasicAuth(w.cfg.User, w.cfg.Password)
	}
	return req, nil
}

// do sends a request and returns the response; the caller closes the body.
func (w *WebDAV) do(ctx context.Context, method string, u *url.URL, body io.Reader, header map[string]string) (*http.Response, error) {
	req, err := w.newRequest(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("targets: WebDAV %s %s: %w", method, strings.TrimRight(u.String(), "/"), unwrapURLError(err))
	}
	return resp, nil
}

func unwrapURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
}

// expect sends a request without a body and accepts the given statuses.
func (w *WebDAV) expect(ctx context.Context, method string, u *url.URL, header map[string]string, ok ...int) (int, error) {
	resp, err := w.do(ctx, method, u, nil, header)
	if err != nil {
		return 0, err
	}
	defer drain(resp)
	for _, s := range ok {
		if resp.StatusCode == s {
			return s, nil
		}
	}
	return resp.StatusCode, w.statusError(method, u, resp)
}

const propfindBody = `<?xml version="1.0" encoding="utf-8"?><propfind xmlns="DAV:"><prop><getcontentlength/><getlastmodified/><resourcetype/></prop></propfind>`

// exists reports whether something is at u.
func (w *WebDAV) exists(ctx context.Context, u *url.URL) (bool, error) {
	status, err := w.expect(ctx, "PROPFIND", u, map[string]string{"Depth": "0", "Content-Type": "application/xml"}, http.StatusMultiStatus, http.StatusNotFound)
	return status == http.StatusMultiStatus, err
}

// ensure creates the collection and its parents when it is not there.
func (w *WebDAV) ensure(ctx context.Context) error {
	ok, err := w.exists(ctx, w.base)
	if err != nil || ok {
		return err
	}
	segs := strings.Split(strings.Trim(w.base.Path, "/"), "/")
	for i := range segs {
		u := *w.base
		u.Path = "/" + strings.Join(segs[:i+1], "/")
		last := i == len(segs)-1
		resp, err := w.do(ctx, "MKCOL", &u, nil, nil)
		if err != nil {
			return err
		}
		drain(resp)
		switch {
		case resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusMethodNotAllowed:
		case last:
			return fmt.Errorf("targets: create the collection %s: %w", w.Location(""), w.statusError("MKCOL", &u, resp))
		}
	}
	return nil
}

// Check implements Target.
func (w *WebDAV) Check(ctx context.Context) error {
	if err := w.ensure(ctx); err != nil {
		return err
	}
	u := w.urlOf(partialName())
	if _, err := w.expect(ctx, "PUT", u, nil, http.StatusCreated, http.StatusNoContent, http.StatusOK); err != nil {
		return fmt.Errorf("targets: %s is not writable: %w", w.Location(""), err)
	}
	_, err := w.expect(ctx, "DELETE", u, nil, http.StatusNoContent, http.StatusOK, http.StatusNotFound)
	return err
}

type webdavUpload struct {
	w              *WebDAV
	final, partial *url.URL
	name           string
	pw             *io.PipeWriter
	done           chan error
	sum            hash.Hash
	n              int64
	err            error
	finished       bool
}

// Create implements Target.
func (w *WebDAV) Create(ctx context.Context, name string) (Upload, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}
	if err := w.ensure(ctx); err != nil {
		return nil, err
	}
	final := w.urlOf(name)
	if ok, err := w.exists(ctx, final); err != nil {
		return nil, err
	} else if ok {
		return nil, fmt.Errorf("targets: %s already exists", w.Location(name))
	}
	partial := w.urlOf(partialName())
	pr, pw := io.Pipe()
	req, err := w.newRequest(ctx, http.MethodPut, partial, pr)
	if err != nil {
		return nil, err
	}
	req.ContentLength = -1 // chunked: the size is not known while streaming
	req.Header.Set("Content-Type", "application/octet-stream")
	u := &webdavUpload{w: w, final: final, partial: partial, name: name, pw: pw, done: make(chan error, 1), sum: sha256.New()}
	go func() {
		resp, err := w.client.Do(req)
		if err != nil {
			_ = pr.CloseWithError(err)
			u.done <- fmt.Errorf("targets: WebDAV PUT %s: %w", w.Location(""), unwrapURLError(err))
			return
		}
		defer drain(resp)
		if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
			_ = pr.CloseWithError(errors.New("the server refused the upload"))
			u.done <- w.statusError("PUT", partial, resp)
			return
		}
		u.done <- nil
	}()
	return u, nil
}

// fail returns the reason the upload stopped: the server's answer when it
// came, else the pipe's error.
func (u *webdavUpload) fail(err error) error {
	select {
	case e := <-u.done:
		u.finished = true
		if e != nil {
			return e
		}
	case <-time.After(5 * time.Second):
	}
	return fmt.Errorf("targets: WebDAV upload to %s: %w", u.w.Location(""), err)
}

func (u *webdavUpload) Write(p []byte) (int, error) {
	if u.err != nil {
		return 0, u.err
	}
	n, err := u.pw.Write(p)
	u.sum.Write(p[:n])
	u.n += int64(n)
	if err != nil {
		u.err = u.fail(err)
	}
	return n, u.err
}

func (u *webdavUpload) Abort(ctx context.Context) {
	_ = u.pw.CloseWithError(errors.New("aborted"))
	if !u.finished {
		select {
		case err := <-u.done:
			_ = err // the answer of an upload that is being thrown away
		case <-time.After(5 * time.Second):
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	_, _ = u.w.expect(ctx, "DELETE", u.partial, nil, http.StatusNoContent, http.StatusOK, http.StatusNotFound)
	// The server may still be handling the cut-off PUT: the body can sit in
	// socket buffers while its handler has not yet created the file, so a
	// DELETE right away finds nothing and the file appears afterwards. Delete
	// it again once the server has had time to give up on the request.
	for _, wait := range []time.Duration{250 * time.Millisecond, time.Second} {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		_, _ = u.w.expect(ctx, "DELETE", u.partial, nil, http.StatusNoContent, http.StatusOK, http.StatusNotFound)
	}
}

// Commit ends the body, reads the temporary file back to compare size and
// checksum and moves it to its name.
func (u *webdavUpload) Commit(ctx context.Context) (Receipt, error) {
	if u.err != nil {
		u.Abort(ctx)
		return Receipt{}, u.err
	}
	_ = u.pw.Close()
	if !u.finished {
		if err := <-u.done; err != nil {
			u.Abort(ctx)
			return Receipt{}, err
		}
	}
	want := hex.EncodeToString(u.sum.Sum(nil))
	if err := u.verify(ctx, want); err != nil {
		u.Abort(ctx)
		return Receipt{}, err
	}
	status, err := u.w.expect(ctx, "MOVE", u.partial, map[string]string{
		"Destination": u.final.String(), "Overwrite": "F",
	}, http.StatusCreated, http.StatusNoContent, http.StatusOK)
	if err != nil {
		u.Abort(ctx)
		if status == http.StatusPreconditionFailed {
			return Receipt{}, fmt.Errorf("targets: %s already exists", u.w.Location(u.name))
		}
		return Receipt{}, fmt.Errorf("targets: move the archive into place: %w", err)
	}
	return Receipt{Size: u.n, SHA256: want, ChecksumVerified: true}, nil
}

func (u *webdavUpload) verify(ctx context.Context, sum string) error {
	resp, err := u.w.do(ctx, http.MethodGet, u.partial, nil, nil)
	if err != nil {
		return fmt.Errorf("targets: verify: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("targets: verify: %w", u.w.statusError("GET", u.partial, resp))
	}
	h := sha256.New()
	n, err := io.Copy(h, resp.Body)
	if err != nil {
		return fmt.Errorf("targets: verify: %w", err)
	}
	if n != u.n {
		return fmt.Errorf("targets: verify: the file has %d bytes, %d were written", n, u.n)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return fmt.Errorf("targets: verify: the checksum of the stored file is %s, expected %s", got, sum)
	}
	return nil
}

// Open implements Target.
func (w *WebDAV) Open(ctx context.Context, name string) (io.ReadCloser, int64, error) {
	if err := ValidName(name); err != nil {
		return nil, 0, err
	}
	u := w.urlOf(name)
	resp, err := w.do(ctx, http.MethodGet, u, nil, nil)
	if err != nil {
		return nil, 0, err
	}
	switch resp.StatusCode {
	case http.StatusOK:
		return resp.Body, resp.ContentLength, nil
	case http.StatusNotFound:
		drain(resp)
		return nil, 0, ErrNotFound
	}
	defer drain(resp)
	return nil, 0, w.statusError("GET", u, resp)
}

// Delete implements Target.
func (w *WebDAV) Delete(ctx context.Context, name string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	_, err := w.expect(ctx, "DELETE", w.urlOf(name), nil, http.StatusNoContent, http.StatusOK, http.StatusNotFound)
	return err
}

type davMultistatus struct {
	Responses []struct {
		Href     string `xml:"DAV: href"`
		Propstat []struct {
			Status string `xml:"DAV: status"`
			Prop   struct {
				Length   string `xml:"DAV: getcontentlength"`
				Modified string `xml:"DAV: getlastmodified"`
				Type     struct {
					Collection *struct{} `xml:"DAV: collection"`
				} `xml:"DAV: resourcetype"`
			} `xml:"DAV: prop"`
		} `xml:"DAV: propstat"`
	} `xml:"DAV: response"`
}

// List implements Target.
func (w *WebDAV) List(ctx context.Context) ([]Object, error) {
	u := *w.base
	u.Path += "/"
	resp, err := w.do(ctx, "PROPFIND", &u, strings.NewReader(propfindBody), map[string]string{"Depth": "1", "Content-Type": "application/xml"})
	if err != nil {
		return nil, err
	}
	defer drain(resp)
	switch resp.StatusCode {
	case http.StatusMultiStatus:
	case http.StatusNotFound:
		return nil, nil
	default:
		return nil, fmt.Errorf("targets: list %s: %w", w.Location(""), w.statusError("PROPFIND", &u, resp))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("targets: list %s: %w", w.Location(""), err)
	}
	var ms davMultistatus
	if err := xml.NewDecoder(bytes.NewReader(body)).Decode(&ms); err != nil {
		return nil, fmt.Errorf("targets: list %s: the server's answer is not WebDAV: %w", w.Location(""), err)
	}
	var out []Object
	for _, r := range ms.Responses {
		hu, err := url.Parse(r.Href)
		if err != nil {
			continue
		}
		p := strings.TrimRight(hu.Path, "/")
		if p == strings.TrimRight(w.base.Path, "/") {
			continue // the collection itself
		}
		name := path.Base(p)
		if name == "." || name == "/" || strings.HasPrefix(name, ".") {
			continue
		}
		for _, ps := range r.Propstat {
			if !strings.Contains(ps.Status, " 200") || ps.Prop.Type.Collection != nil {
				continue
			}
			size, _ := strconv.ParseInt(strings.TrimSpace(ps.Prop.Length), 10, 64)
			mod, _ := http.ParseTime(strings.TrimSpace(ps.Prop.Modified))
			out = append(out, Object{Name: name, Size: size, Modified: mod})
			break
		}
	}
	return out, nil
}
