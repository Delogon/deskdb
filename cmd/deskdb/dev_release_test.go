//go:build !dev

package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// The scale rig's commands exist only in a development build (M7-D04): a
// release binary answers `deskdb dev` as it does for a command it does not
// have, and its usage text does not mention them.
func TestDevCommandIsNotInAReleaseBuild(t *testing.T) {
	var out, errOut bytes.Buffer
	err := run(context.Background(), []string{"dev", "seed-large"}, &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Fatalf("deskdb dev in a release build: %v", err)
	}
	if strings.Contains(usageText, "deskdb dev") {
		t.Errorf("the usage text of a release build mentions deskdb dev")
	}
}
