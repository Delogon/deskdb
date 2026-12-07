package outbound

import (
	"context"
	"errors"
	"net"
	"net/url"
)

// Reason says why a call through a Client failed.
type Reason string

// The reasons Describe tells apart.
const (
	// ReasonSelf: the host is one of the server's own addresses.
	ReasonSelf Reason = "self"
	// ReasonBlocked: the address is private, internal or reserved.
	ReasonBlocked Reason = "blocked"
	// ReasonPort: the port is not one the client calls.
	ReasonPort Reason = "port"
	// ReasonTooLarge: the response passed the size limit.
	ReasonTooLarge Reason = "too_large"
	// ReasonTimeout: the receiver did not answer in time.
	ReasonTimeout Reason = "timeout"
	// ReasonCancelled: the caller gave up.
	ReasonCancelled Reason = "cancelled"
	// ReasonConnection: any other failure to reach the receiver or to read
	// its answer.
	ReasonConnection Reason = "connection"
)

// Describe classifies the error of a call and says it in words that are safe
// to show and to store. The text never includes the URL, which can carry
// credentials in its query: a *url.Error is opened up first. Callers choose
// their own wording per Reason, and decide whether a retry can help.
func Describe(err error) (Reason, string) {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	var netErr net.Error
	switch {
	case errors.Is(err, ErrSelf):
		return ReasonSelf, "it is this server's own address, and a call to itself could start the run again and again."
	case errors.Is(err, ErrBlocked):
		return ReasonBlocked, "its address is not allowed (private and internal addresses are refused)."
	case errors.Is(err, ErrPort):
		return ReasonPort, "its port is not allowed (only 80, 443 and ports from 1024 up can be called)."
	case errors.Is(err, ErrResponseTooLarge):
		return ReasonTooLarge, "the response is too large."
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return ReasonTimeout, "it did not answer in time."
	case errors.Is(err, context.Canceled):
		return ReasonCancelled, "the call was cancelled."
	}
	return ReasonConnection, err.Error()
}
