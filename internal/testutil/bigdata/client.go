package bigdata

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/Delogon/deskdb/internal/kernel"
)

// answer is what a request returned.
type answer struct {
	status     int
	retryAfter int
	body       []byte
	bytes      int64
}

// statusError is a request the server answered with a status the caller did
// not expect. ProblemType and Detail come from the problem document in the
// body, when there is one, so callers classify a refusal by what the server
// said and not by matching the text of the error.
type statusError struct {
	Method, Path string
	Status       int
	ProblemType  string
	Detail       string
	Body         string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("%s %s: status %d: %s", e.Method, e.Path, e.Status, kernel.ClipBytes(e.Body, 300))
}

func newStatusError(method, path string, a answer) *statusError {
	e := &statusError{Method: method, Path: path, Status: a.status, Body: string(a.body)}
	var p struct {
		Type   string `json:"type"`
		Detail string `json:"detail"`
	}
	if json.Unmarshal(a.body, &p) == nil {
		e.ProblemType, e.Detail = p.Type, p.Detail
	}
	return e
}

// request is one call of the client.
type request struct {
	method, path string
	// body is sent as JSON; raw (with contentType and header) is sent as it is.
	body        any
	raw         []byte
	contentType string
	header      map[string]string
	// session sends it with the admin's session cookie instead of the token.
	session bool
	// discard counts and throws the body away when the call succeeded (an
	// export is as big as the table).
	discard bool
	// want are the statuses that count as success (default 200, 201, 202).
	want []int
	// waits receives the time spent waiting for the rate limit, h.waited when
	// nil. Requests that run next to timed ones pass their own, so their
	// waits are not taken off the time of the others.
	waits *atomic.Int64
}

// do sends a request once.
func (h *Harness) do(ctx context.Context, r request) (answer, error) {
	in := r.raw
	contentType := r.contentType
	if in == nil && r.body != nil {
		var err error
		if in, err = json.Marshal(r.body); err != nil {
			return answer{}, err
		}
		contentType = "application/json"
	}
	var rd io.Reader
	if in != nil {
		rd = bytes.NewReader(in)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, h.opt.URL+r.path, rd)
	if err != nil {
		return answer{}, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range r.header {
		req.Header.Set(k, v)
	}
	client := h.api
	if r.session {
		client = h.sessionClient
		req.Header.Set("Origin", h.opt.Origin)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	} else {
		req.Header.Set("Authorization", "Bearer "+h.m.Token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	a := answer{status: resp.StatusCode}
	a.retryAfter, _ = strconv.Atoi(resp.Header.Get("Retry-After"))
	if r.discard && resp.StatusCode < 300 {
		a.bytes, err = io.Copy(io.Discard, resp.Body)
		return a, err
	}
	a.body, err = io.ReadAll(resp.Body)
	a.bytes = int64(len(a.body))
	return a, err
}

// send is the one place that waits out the rate limit of the token (429):
// as long as the server says, not counted as the time of an operation. Any
// other status that is not wanted comes back as a *statusError.
func (h *Harness) send(ctx context.Context, r request) (answer, error) {
	waits := r.waits
	if waits == nil {
		waits = &h.waited
	}
	for {
		a, err := h.do(ctx, r)
		if err != nil {
			return a, err
		}
		if a.status == http.StatusTooManyRequests {
			wait := time.Duration(a.retryAfter) * time.Second
			if wait <= 0 || wait > time.Minute {
				wait = 5 * time.Second
			}
			waits.Add(int64(wait))
			h.throttled.Add(1)
			select {
			case <-ctx.Done():
				return a, ctx.Err()
			case <-time.After(wait):
			}
			continue
		}
		want := r.want
		if len(want) == 0 {
			want = []int{200, 201, 202}
		}
		for _, w := range want {
			if a.status == w {
				return a, nil
			}
		}
		return a, newStatusError(r.method, r.path, a)
	}
}

// call is send with the token and a JSON body.
func (h *Harness) call(ctx context.Context, method, path string, body any, want ...int) (answer, error) {
	return h.send(ctx, request{method: method, path: path, body: body, want: want})
}

// poll calls f every interval until it says it is done or the time is up.
func poll(ctx context.Context, every, limit time.Duration, f func() (bool, error)) error {
	deadline := time.Now().Add(limit)
	for {
		done, err := f()
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("not done after %s", limit)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(every):
		}
	}
}

// waitHealthy waits until the server answers its health check, for after a
// restart.
func (h *Harness) waitHealthy(ctx context.Context) bool {
	err := poll(ctx, time.Second, 2*time.Minute, func() (bool, error) {
		a, err := h.do(ctx, request{method: http.MethodGet, path: "/healthz"})
		return err == nil && a.status == http.StatusOK, nil
	})
	return err == nil
}
