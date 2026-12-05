package targets

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"time"
)

// Steps of a probe, in order.
const (
	StepConnect = "connect"
	StepWrite   = "write"
	StepRead    = "read"
	StepDelete  = "delete"
)

// ProbeError is the first step of a probe that failed and why, worded for
// the admin who is setting the target up.
type ProbeError struct {
	Step string
	Err  error
}

func (e *ProbeError) Error() string { return e.Step + ": " + e.Err.Error() }
func (e *ProbeError) Unwrap() error { return e.Err }

// Probe writes a small object, reads it back, compares it and deletes it. It
// is what "Test" does in the admin panel and proves that the credentials, the
// folder and the permissions work for everything a backup and its retention
// need. The object's name does not start with ArchivePrefix, so that a probe
// that is interrupted leaves nothing that retention or the history takes for
// an archive. The error, if any, is a *ProbeError.
func Probe(ctx context.Context, t Target) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	step := func(name string, err error) error {
		if err == nil {
			return nil
		}
		return &ProbeError{Step: name, Err: err}
	}
	if err := step(StepConnect, t.Check(ctx)); err != nil {
		return err
	}
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	name := "deskdb-test-" + hex.EncodeToString(rnd[:]) + ".txt"
	payload := bytes.Repeat([]byte("deskdb target test\n"), 64)

	up, err := t.Create(ctx, name)
	if err != nil {
		return step(StepWrite, err)
	}
	if _, err := up.Write(payload); err != nil {
		up.Abort(ctx)
		return step(StepWrite, err)
	}
	if _, err := up.Commit(ctx); err != nil {
		return step(StepWrite, err)
	}
	// From here on the object exists: it is removed whatever happens.
	cleanup := func() { _ = t.Delete(context.WithoutCancel(ctx), name) }

	r, size, err := t.Open(ctx, name)
	if err != nil {
		cleanup()
		return step(StepRead, err)
	}
	got, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil {
		cleanup()
		return step(StepRead, err)
	}
	if !bytes.Equal(got, payload) || (size >= 0 && size != int64(len(payload))) {
		cleanup()
		return step(StepRead, errors.New("what was read back is not what was written"))
	}
	if err := t.Delete(ctx, name); err != nil {
		return step(StepDelete, err)
	}
	objs, err := t.List(ctx)
	if err != nil {
		return step(StepDelete, fmt.Errorf("list: %w", err))
	}
	for _, o := range objs {
		if o.Name == name {
			return step(StepDelete, errors.New("the test object is still there after it was deleted (does the account lack the right to delete?)"))
		}
	}
	return nil
}
