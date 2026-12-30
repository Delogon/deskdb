package main

import (
	"os"
	"testing"
)

func TestGeneratedFilesAreCurrent(t *testing.T) {
	for target, make := range targets {
		got, err := os.ReadFile("../../" + target)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != make() {
			t.Errorf("%s is stale: run `make gen-api`", target)
		}
	}
}
