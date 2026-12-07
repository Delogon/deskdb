//go:build dev

package app

import "os"

// devVectorMinVersion lets the scale rig (docs/SCALE.md) run search by meaning
// on a pgvector older than DeskDB's minimum, which is what a build machine
// may have. A development build only: the release binary has no such switch.
func devVectorMinVersion() string { return os.Getenv("SCALE_RIG_PGVECTOR_MIN") }
