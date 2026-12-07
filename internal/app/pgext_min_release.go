//go:build !dev

package app

// devVectorMinVersion is empty in a release build: pgext's own minimum applies.
func devVectorMinVersion() string { return "" }
