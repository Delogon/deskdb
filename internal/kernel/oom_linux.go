//go:build linux

package kernel

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

const procOOMScoreAdj = "/proc/self/oom_score_adj"

// RaiseOOMScoreAdj makes the kernel's out-of-memory killer prefer this process
// over the PostgreSQL postmaster (which keeps the default of 0, or lower in
// the usual container images): the app restarts in seconds and loses nothing,
// a killed postmaster means crash recovery. It raises /proc/self/oom_score_adj
// to at least target and never lowers it. It reports the old and the new
// value; changed is false when the value was already high enough. A failure to
// write (read-only /proc, no permission) is returned for the caller to log at
// low level, it is never fatal.
func RaiseOOMScoreAdj(target int) (old, now int, changed bool, err error) {
	return raiseOOMScoreAdj(procOOMScoreAdj, target)
}

func raiseOOMScoreAdj(path string, target int) (old, now int, changed bool, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, false, err
	}
	old, err = strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		return 0, 0, false, fmt.Errorf("parse %s: %w", path, err)
	}
	if old >= target {
		return old, old, false, nil
	}
	// Raising is always allowed for an unprivileged process; lowering is not.
	if err := os.WriteFile(path, []byte(strconv.Itoa(target)), 0); err != nil {
		return old, old, false, err
	}
	return old, target, true, nil
}
