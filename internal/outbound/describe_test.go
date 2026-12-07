package outbound

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestDescribeNeverIncludesTheURL(t *testing.T) {
	const secret = "https://hooks.example.org/path?token=s3cret"
	wrap := func(err error) error { return &url.Error{Op: "Post", URL: secret, Err: err} }
	for _, tc := range []struct {
		err  error
		want Reason
	}{
		{wrap(fmt.Errorf("%w: example.org resolves to 10.0.0.1", ErrBlocked)), ReasonBlocked},
		{wrap(fmt.Errorf("%w: localhost", ErrSelf)), ReasonSelf},
		{wrap(fmt.Errorf("%w: 25", ErrPort)), ReasonPort},
		{wrap(ErrResponseTooLarge), ReasonTooLarge},
		{wrap(context.DeadlineExceeded), ReasonTimeout},
		{wrap(context.Canceled), ReasonCancelled},
		{wrap(errors.New("dial tcp 192.0.2.1:443: connect: connection refused")), ReasonConnection},
	} {
		reason, text := Describe(tc.err)
		if reason != tc.want {
			t.Errorf("%v: reason %q, want %q", tc.err, reason, tc.want)
		}
		if text == "" || strings.Contains(text, "s3cret") || strings.Contains(text, "hooks.example.org") {
			t.Errorf("%v: text %q", tc.err, text)
		}
	}
}

// The timeout of http.Client is recognised without matching its text.
func TestDescribeKnowsAClientTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
	}))
	defer srv.Close()
	client := &http.Client{Timeout: 30 * time.Millisecond}
	_, err := client.Get(srv.URL + "/?token=s3cret")
	if err == nil {
		t.Fatal("no error")
	}
	reason, text := Describe(err)
	if reason != ReasonTimeout || strings.Contains(text, "s3cret") {
		t.Fatalf("%q %q for %v", reason, text, err)
	}
}
