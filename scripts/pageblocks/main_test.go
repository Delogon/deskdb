package main

import (
	"os"
	"testing"
)

func TestGeneratedTypesAreCurrent(t *testing.T) {
	got, err := os.ReadFile("../../" + target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != render() {
		t.Fatalf("%s is stale: run `make gen-api`", target)
	}
}
