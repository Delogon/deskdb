//go:build !unix

package diskguard

func isNoSpace(error) bool { return false }
