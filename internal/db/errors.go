package db

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

// IsUniqueViolation reports that a value clashed on a unique constraint.
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// UniqueConstraintName returns the name of the violated unique constraint or
// index, or empty when err is not a unique violation.
func UniqueConstraintName(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return pgErr.ConstraintName
	}
	return ""
}

// IsForeignKeyViolation reports that a value referenced a row that does not
// exist.
func IsForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

// IsQueryCanceled reports a statement that PostgreSQL cancelled (57014): its
// statement timeout, or a cancel request.
func IsQueryCanceled(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "57014"
}

// IsStatementTimeout reports a statement cut by its time limit: a cancelled
// statement (57014) that is not the caller's own context ending.
func IsStatementTimeout(err error) bool {
	return IsQueryCanceled(err) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

// IsUndefined reports that a table or a column of the statement does not exist
// (42P01, 42703): somebody removed or converted it since its name was read.
func IsUndefined(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (pgErr.Code == "42P01" || pgErr.Code == "42703")
}

// IsLockTimeout reports a statement that gave up waiting for a lock (55P03).
func IsLockTimeout(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "55P03"
}
