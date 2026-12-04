package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestConfigMasksSMTPPassword(t *testing.T) {
	var out bytes.Buffer
	err := printConfig([]string{
		"DESKDB_DATABASE_URL=postgres://deskdb:dbpass@127.0.0.1/deskdb",
		"DESKDB_PUBLIC_ORIGIN=https://db.example.org",
		"DESKDB_SMTP_HOST=smtp.example.org",
		"DESKDB_SMTP_USER=mailer",
		"DESKDB_SMTP_PASSWORD=mail-secret",
		"DESKDB_SMTP_FROM=db@example.org",
	}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "mail-secret") || strings.Contains(out.String(), "dbpass") {
		t.Fatalf("a secret is printed:\n%s", out.String())
	}
	var got struct {
		SMTP *maskedSMTP `json:"smtp"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := maskedSMTP{Host: "smtp.example.org", Port: 587, TLS: "starttls", User: "mailer", Password: "REDACTED", From: "<db@example.org>"}
	if got.SMTP == nil || *got.SMTP != want {
		t.Fatalf("smtp %+v, want %+v", got.SMTP, want)
	}
}

func TestConfigShowsMissingSMTPAsNull(t *testing.T) {
	var out bytes.Buffer
	if err := printConfig([]string{
		"DESKDB_DATABASE_URL=postgres://deskdb@127.0.0.1/deskdb",
		"DESKDB_PUBLIC_ORIGIN=https://db.example.org",
	}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"smtp": null`) {
		t.Fatalf("no SMTP section:\n%s", out.String())
	}
}
