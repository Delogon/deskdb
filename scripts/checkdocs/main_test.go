package main

import (
	"strings"
	"testing"
)

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{
		"Reverse proxy with HTTPS": "reverse-proxy-with-https",
		"`deskdb migrate`":         "deskdb-migrate",
		"1. The data model":        "1-the-data-model",
		"Setup scorecard (#88)":    "setup-scorecard-88",
		"What's [new](x.md)?":      "whats-new",
		"Encrypted archives":       "encrypted-archives",
	} {
		if got := slug(in); got != want {
			t.Errorf("slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStripCode(t *testing.T) {
	got := stripCode("a [x](y.md)\n```\n[z](none.md)\n```\n`[q](no.md)` b")
	if n := len(linkRe.FindAllString(got, -1)); n != 1 || strings.Contains(got, "none.md") {
		t.Errorf("links in code were not removed: %q", got)
	}
}
