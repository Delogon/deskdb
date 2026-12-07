// Package kernel holds the small shared core every module builds on:
// configuration, logging, identifiers, error types and exact JSON decoding.
package kernel

import (
	"errors"
	"time"
)

// NotFoundError reports that an object does not exist or that the caller is
// not allowed to see it. Both look the same from the outside, so the API never
// confirms the existence of an object in another workspace.
type NotFoundError struct {
	What string
}

func (e *NotFoundError) Error() string { return e.What + " not found" }

// NotFound returns a NotFoundError for the named kind of object.
func NotFound(what string) error { return &NotFoundError{What: what} }

// InvalidError reports input that failed validation or cannot be applied.
type InvalidError struct {
	Reason string
	// Field names the input the reason is about, when it is a single value.
	Field string
	// Code, when set, tells a client which rule the input broke, so it can
	// show its own words. It becomes the problem type
	// "urn:deskdb:problem:<code>".
	Code string
}

func (e *InvalidError) Error() string { return e.Reason }

// Invalid returns an InvalidError with the given reason.
func Invalid(reason string) error { return &InvalidError{Reason: reason} }

// InvalidWithCode returns an InvalidError a client can recognise by its code.
func InvalidWithCode(code, field, reason string) error {
	return &InvalidError{Reason: reason, Field: field, Code: code}
}

// UnauthorizedError reports a missing or expired session.
type UnauthorizedError struct{}

func (e *UnauthorizedError) Error() string { return "authentication required" }

// Unauthorized returns an UnauthorizedError.
func Unauthorized() error { return &UnauthorizedError{} }

// ForbiddenError reports that the caller may see an object but may not do
// what it asked with it, for example a viewer editing a record.
type ForbiddenError struct {
	Reason string
	// Code, when set, tells a client what it can do about the refusal, such
	// as confirming who the person is. It becomes the problem type
	// "urn:deskdb:problem:<code>".
	Code string
}

func (e *ForbiddenError) Error() string { return e.Reason }

// Forbidden returns a ForbiddenError with the given reason.
func Forbidden(reason string) error { return &ForbiddenError{Reason: reason} }

// The codes of a refusal a client can act on.
const (
	// CodeReauthenticate: the action is sensitive and the person must
	// confirm who they are again (POST /auth/reauthenticate).
	CodeReauthenticate = "reauthentication-required"
	// CodeTwoFactorRequired: the workspace requires a session signed in with
	// a second factor.
	CodeTwoFactorRequired = "two-factor-required"
	// CodeQuotaExceeded: the workspace reached a limit an instance admin set
	// (bases or attachment storage). Nothing is removed; only growth stops.
	CodeQuotaExceeded = "quota-exceeded"
	// CodeSecondFactorEnrolment: an instance admin without a second factor
	// may only set one up (M5-S11) and sign out.
	CodeSecondFactorEnrolment = "second-factor-enrolment-required"
	// CodeCommonPassword and CodeBreachedPassword: the password is on the
	// built-in block list, or in a known breach (M5-S11).
	CodeCommonPassword   = "common-password"
	CodeBreachedPassword = "breached-password"
)

// ForbiddenWithCode returns a ForbiddenError a client can act on.
func ForbiddenWithCode(code, reason string) error {
	return &ForbiddenError{Reason: reason, Code: code}
}

// AsForbidden reports whether err is a ForbiddenError.
func AsForbidden(err error) bool {
	var target *ForbiddenError
	return errors.As(err, &target)
}

// ConflictError reports a valid request that cannot be applied in the current
// state, for example creating a second object with a name that must be unique.
type ConflictError struct {
	Reason string
}

func (e *ConflictError) Error() string { return e.Reason }

// Conflict returns a ConflictError with the given reason.
func Conflict(reason string) error { return &ConflictError{Reason: reason} }

// RejectedError reports credentials or a token that was not accepted.
type RejectedError struct {
	Reason string
}

func (e *RejectedError) Error() string { return e.Reason }

// Rejected returns a RejectedError with the given reason.
func Rejected(reason string) error { return &RejectedError{Reason: reason} }

// TooManyError reports that a caller has exceeded a rate limit. RetryAfter is
// how long the caller should wait.
type TooManyError struct {
	RetryAfter time.Duration
}

func (e *TooManyError) Error() string { return "too many attempts; try again later" }

// TooMany returns a TooManyError.
func TooMany(retryAfter time.Duration) error { return &TooManyError{RetryAfter: retryAfter} }

// AsNotFound reports whether err is a NotFoundError.
func AsNotFound(err error) bool {
	var target *NotFoundError
	return errors.As(err, &target)
}

// Refusal says whether err is a refusal the caller can be told about as it
// stands: a missing object, input that failed validation, a forbidden or
// conflicting request, rejected credentials or a rate limit. It returns the
// words to show. A consumer with its own wording for one kind checks that
// kind first. Anything else, such as a database failure, is not a refusal.
func Refusal(err error) (reason string, ok bool) {
	var (
		notFound  *NotFoundError
		invalid   *InvalidError
		forbidden *ForbiddenError
		conflict  *ConflictError
		rejected  *RejectedError
		tooMany   *TooManyError
	)
	switch {
	case errors.As(err, &notFound):
		return notFound.Error(), true
	case errors.As(err, &invalid):
		return invalid.Reason, true
	case errors.As(err, &forbidden):
		return forbidden.Reason, true
	case errors.As(err, &conflict):
		return conflict.Reason, true
	case errors.As(err, &rejected):
		return rejected.Reason, true
	case errors.As(err, &tooMany):
		return "Too many requests. Wait a little and try again.", true
	}
	return "", false
}

// IsRefusal reports whether err is a refusal, as Refusal says.
func IsRefusal(err error) bool {
	_, ok := Refusal(err)
	return ok
}

// AsUnauthorized reports whether err is an UnauthorizedError.
func AsUnauthorized(err error) bool {
	var target *UnauthorizedError
	return errors.As(err, &target)
}
