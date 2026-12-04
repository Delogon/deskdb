package main

import (
	"testing"

	"github.com/Delogon/deskdb/internal/kernel"
)

// Every recognised key has a description, and no description is left behind
// for a key that no longer exists.
func TestEveryKeyIsDescribed(t *testing.T) {
	known := map[string]bool{}
	for _, k := range kernel.KnownKeys() {
		known[k] = true
		if _, ok := settings[k]; !ok {
			t.Errorf("%s has no entry in settings", k)
		}
	}
	for k := range settings {
		if !known[k] {
			t.Errorf("settings describes %s, which the server does not recognise", k)
		}
	}
	if _, err := generate(); err != nil {
		t.Fatal(err)
	}
}
