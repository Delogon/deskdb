//go:build !unix

package diskguard

func deviceID(string) string { return "" }
