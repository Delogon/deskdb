//go:build !linux

package main

// hideFromSameUser does nothing outside Linux.
func hideFromSameUser() error { return nil }
