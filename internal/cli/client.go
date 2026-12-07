package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client talks to one DeskDB server with one token.
type Client struct {
	base  string
	token string
	agent string
	http  *http.Client
}

// NewClient makes a client for the server at base. It sends the token as a
// bearer credential and names itself "deskdb-cli/<version>" on every request.
func NewClient(base, token, version string) *Client {
	return &Client{
		base: strings.TrimRight(base, "/"), token: token, agent: "deskdb-cli/" + version,
		http: &http.Client{Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 10 * time.Minute, // an import parses before it answers
			MaxIdleConns:          4,
			IdleConnTimeout:       30 * time.Second,
		},
			// A redirect is not followed: the bearer token would go along,
			// to another scheme or host too.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// String never shows the token.
func (c *Client) String() string { return "deskdb client for " + c.base }

// ProblemError is a request the server refused, with its problem details
// (RFC 9457).
type ProblemError struct {
	Status int
	Title  string
	Detail string
	Type   string
	Errors []string
	// RetryAfter is the Retry-After header of the answer, when it had one.
	RetryAfter time.Duration
}

func (e *ProblemError) Error() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "the server refused the request (%d %s)", e.Status, http.StatusText(e.Status))
	text := e.Detail
	if text == "" && e.Title != http.StatusText(e.Status) {
		text = e.Title
	}
	if text != "" {
		sb.WriteString(": " + text)
	}
	for _, m := range e.Errors {
		sb.WriteString("\n  - " + m)
	}
	return sb.String()
}

// do sends a request and returns the open response when it succeeded.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body io.Reader, contentType string) (*http.Response, error) {
	u := c.base + "/api/v1" + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("User-Agent", c.agent)
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// net/http errors carry the URL, never a header.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("cannot reach %s: %w", c.base, err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	return nil, problemFrom(resp)
}

func problemFrom(resp *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	p := &ProblemError{Status: resp.StatusCode, Title: http.StatusText(resp.StatusCode)}
	if n, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && n > 0 {
		p.RetryAfter = time.Duration(n) * time.Second
	}
	var doc struct {
		Title  string `json:"title"`
		Detail string `json:"detail"`
		Type   string `json:"type"`
		Errors []struct {
			Message  string `json:"message"`
			Location string `json:"location"`
		} `json:"errors"`
	}
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if strings.HasSuffix(mt, "json") && json.Unmarshal(data, &doc) == nil {
		if doc.Title != "" {
			p.Title = doc.Title
		}
		p.Detail, p.Type = doc.Detail, doc.Type
		for _, e := range doc.Errors {
			m := e.Message
			if e.Location != "" {
				m = e.Location + ": " + m
			}
			p.Errors = append(p.Errors, m)
		}
	}
	if p.Status == http.StatusTooManyRequests {
		if ra := resp.Header.Get("Retry-After"); ra != "" {
			p.Detail = strings.TrimSpace(p.Detail + " Retry after " + ra + " seconds.")
		}
	}
	return p
}

// JSON sends a request with an optional JSON body and decodes a JSON answer
// into out, when out is not nil.
func (c *Client) JSON(ctx context.Context, method, path string, query url.Values, in, out any) error {
	var body io.Reader
	ct := ""
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, ct = bytes.NewReader(data), "application/json"
	}
	resp, err := c.do(ctx, method, path, query, body, ct)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("the server's answer to %s %s is not valid JSON: %w", method, path, err)
	}
	return nil
}

// Stream sends a JSON body and returns the open answer body, for downloads.
func (c *Client) Stream(ctx context.Context, method, path string, in any) (io.ReadCloser, error) {
	data, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(ctx, method, path, nil, bytes.NewReader(data), "application/json")
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// formPart is one field of a multipart form; file parts carry a name.
type formPart struct {
	name     string
	filename string
	value    string
	file     io.Reader
}

// Multipart posts a multipart form and decodes the JSON answer into out.
func (c *Client) Multipart(ctx context.Context, path string, parts []formPart, out any) error {
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		err := func() error {
			for _, p := range parts {
				if p.file != nil {
					w, err := mw.CreateFormFile(p.name, p.filename)
					if err != nil {
						return err
					}
					if _, err := io.Copy(w, p.file); err != nil {
						return err
					}
					continue
				}
				if err := mw.WriteField(p.name, p.value); err != nil {
					return err
				}
			}
			return mw.Close()
		}()
		_ = pw.CloseWithError(err)
	}()
	resp, err := c.do(ctx, http.MethodPost, path, nil, pr, mw.FormDataContentType())
	if err != nil {
		_ = pr.Close()
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	return json.NewDecoder(resp.Body).Decode(out)
}
