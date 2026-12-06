//go:build !dev

package main

import (
	"context"
	"fmt"
	"io"
)

// usageDev is empty in a release build: the development commands are not in
// it (dev_seed_large.go, tag dev).
const usageDev = ""

// devCommand answers as the switch does for a command that does not exist.
func devCommand(context.Context, []string, []string, io.Writer, io.Writer) error {
	return fmt.Errorf("unknown command %q (the dev commands exist only in a development build, go build -tags dev)", "dev")
}
