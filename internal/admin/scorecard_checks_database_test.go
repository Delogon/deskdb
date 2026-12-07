package admin

import (
	"context"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/scorecard"
)

func noEnv(string) string { return "" }

func TestDecideChecksums(t *testing.T) {
	for in, want := range map[string]scorecard.Status{"on": scorecard.StatusPass, "off": scorecard.StatusFailing, "inprogress-on": scorecard.StatusWarning} {
		r, _ := decideChecksums(in)
		if r.Status != want {
			t.Errorf("%s: %s", in, r.Status)
		}
	}
	r, _ := decideChecksums("off")
	if !strings.Contains(r.Detail, "pg_checksums --enable") {
		t.Errorf("the failing sentence lacks the fix: %s", r.Detail)
	}
}

func TestDecideChecksumFailures(t *testing.T) {
	now := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		f    checksumFacts
		want scorecard.Status
		code string
	}{
		{checksumFacts{On: false}, scorecard.StatusSkipped, "unchecked"},
		{checksumFacts{On: true}, scorecard.StatusPass, "none"},
		{checksumFacts{On: true, Failures: 3, Last: &now}, scorecard.StatusFailing, "failures"},
		{checksumFacts{On: true, Failures: 1}, scorecard.StatusFailing, "failures"},
	}
	for _, c := range cases {
		r, _ := decideChecksumFailures(c.f)
		if r.Status != c.want || r.Code != c.code {
			t.Errorf("%+v: %s/%s", c.f, r.Status, r.Code)
		}
	}
}

func TestDecideCollation(t *testing.T) {
	if r, _ := decideCollation(nil, 0); r.Status != scorecard.StatusSkipped {
		t.Errorf("no version: %s", r.Status)
	}
	if r, _ := decideCollation(nil, 2); r.Status != scorecard.StatusPass {
		t.Errorf("equal: %s", r.Status)
	}
	r, _ := decideCollation([]collationMismatch{{"database x", "2.36", "2.39"}}, 2)
	if r.Status != scorecard.StatusWarning || !strings.Contains(r.Detail, "2.36") || !strings.Contains(r.Detail, "REINDEX") {
		t.Errorf("mismatch: %+v", r)
	}
}

func TestDecideWraparound(t *testing.T) {
	cases := []struct {
		f    ageFacts
		want scorecard.Status
	}{
		{ageFacts{5, 5}, scorecard.StatusPass},
		{ageFacts{ageWarn - 1, 0}, scorecard.StatusPass},
		{ageFacts{ageWarn, 0}, scorecard.StatusWarning},
		{ageFacts{0, ageWarn + 1}, scorecard.StatusWarning},
		{ageFacts{ageFailing - 1, 0}, scorecard.StatusWarning},
		{ageFacts{ageFailing, 0}, scorecard.StatusFailing},
		{ageFacts{0, ageFailing}, scorecard.StatusFailing},
	}
	for _, c := range cases {
		if r, _ := decideWraparound(c.f); r.Status != c.want {
			t.Errorf("%+v: %s", c.f, r.Status)
		}
	}
}

func TestDecideTransactions(t *testing.T) {
	cases := []struct {
		f    txFacts
		want scorecard.Status
		code string
	}{
		{txFacts{}, scorecard.StatusPass, "ok"},
		{txFacts{OldestOpen: time.Hour}, scorecard.StatusPass, "ok"},
		{txFacts{OldestOpen: time.Hour + time.Minute}, scorecard.StatusWarning, "open"},
		{txFacts{OldestPrepared: 3 * time.Hour, Prepared: 1}, scorecard.StatusWarning, "prepared"},
		{txFacts{OldestOpen: 5 * time.Hour, OldestPrepared: 2 * time.Hour, Prepared: 2}, scorecard.StatusWarning, "prepared"},
	}
	for _, c := range cases {
		if r, _ := decideTransactions(c.f); r.Status != c.want || r.Code != c.code {
			t.Errorf("%+v: %s/%s", c.f, r.Status, r.Code)
		}
	}
}

func TestDecideReplicationSlots(t *testing.T) {
	if r, _ := decideReplicationSlots(nil); r.Status != scorecard.StatusPass {
		t.Error("none")
	}
	r, _ := decideReplicationSlots([]string{"a", "b"})
	if r.Status != scorecard.StatusWarning || !strings.Contains(r.Detail, "a, b") {
		t.Errorf("inactive: %+v", r)
	}
}

func TestParseDBEndpoint(t *testing.T) {
	cases := []struct {
		url, hosts, mode string
	}{
		{"postgres://u:p@localhost:5432/d", "localhost", "prefer"},
		{"postgres://u:p@db.example.org/d?sslmode=verify-full", "db.example.org", "verify-full"},
		{"postgres://u@/d?host=/var/run/postgresql", "/var/run/postgresql", "prefer"},
		{"postgres:///d", "/var/run/postgresql", "prefer"},
		{"postgres://u:p@[::1]:5432/d?sslmode=disable", "::1", "disable"},
		{"postgres://u:p@a:1,b:2/d", "a,b", "prefer"},
	}
	for _, c := range cases {
		ep, err := parseDBEndpoint(c.url, noEnv)
		if err != nil || strings.Join(ep.Hosts, ",") != c.hosts || ep.SSLMode != c.mode {
			t.Errorf("%s: %+v %v", c.url, ep, err)
		}
	}
	ep, _ := parseDBEndpoint("postgres://u@h/d", func(k string) string {
		return map[string]string{"PGSSLMODE": "require"}[k]
	})
	if ep.SSLMode != "require" {
		t.Errorf("PGSSLMODE ignored: %+v", ep)
	}
}

func TestClassifyHostAndDecideTLS(t *testing.T) {
	old := lookupHost
	defer func() { lookupHost = old }()
	table := map[string][]string{
		"postgres":    {"172.18.0.2"},
		"db.public":   {"203.0.113.9"},
		"mixed":       {"10.0.0.1", "203.0.113.9"},
		"loop.name":   {"127.0.0.2"},
		"tailnet":     {"100.100.1.1"},
		"v6.private":  {"fd00::5"},
		"v6.linklocl": {"fe80::1"},
	}
	lookupHost = func(_ context.Context, h string) ([]netip.Addr, error) {
		var out []netip.Addr
		for _, a := range table[h] {
			out = append(out, netip.MustParseAddr(a))
		}
		return out, nil
	}
	ctx := context.Background()
	want := map[string]hostClass{
		"/var/run/postgresql": hostLocal, "localhost": hostLocal, "127.0.0.1": hostLocal, "::1": hostLocal,
		"postgres": hostPrivate, "db.public": hostPublic, "mixed": hostPublic, "loop.name": hostLocal,
		"tailnet": hostPrivate, "v6.private": hostPrivate, "v6.linklocl": hostPrivate,
		"8.8.8.8": hostPublic, "192.168.1.5": hostPrivate, "nowhere": hostUnknown,
	}
	for h, w := range want {
		if got := classifyHost(ctx, h); got != w {
			t.Errorf("%s: %d, want %d", h, got, w)
		}
	}

	tls := func(mode string, cs ...hostClass) scorecard.Status {
		r, _ := decideTLS(dbEndpoint{Hosts: []string{"h"}, SSLMode: mode}, cs)
		return r.Status
	}
	if tls("disable", hostLocal) != scorecard.StatusPass {
		t.Error("local with sslmode disable must pass")
	}
	for _, m := range []string{"disable", "allow", "prefer", "require", "verify-ca"} {
		if tls(m, hostPublic) != scorecard.StatusFailing {
			t.Errorf("public %s", m)
		}
		if tls(m, hostPrivate) != scorecard.StatusWarning {
			t.Errorf("private %s", m)
		}
	}
	if tls("verify-full", hostPublic) != scorecard.StatusPass || tls("verify-full", hostPrivate) != scorecard.StatusPass {
		t.Error("verify-full passes")
	}
	if tls("require", hostLocal, hostPrivate) != scorecard.StatusWarning || tls("require", hostLocal, hostPublic) != scorecard.StatusFailing {
		t.Error("the worst host decides")
	}
	if tls("bogus", hostPublic) != scorecard.StatusFailing {
		t.Error("an unknown sslmode is not verified")
	}
}

func TestDecideClock(t *testing.T) {
	t0 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	rtt := 200 * time.Millisecond
	cases := []struct {
		offset time.Duration
		want   scorecard.Status
	}{
		{0, scorecard.StatusPass},
		{29 * time.Second, scorecard.StatusPass},
		{31 * time.Second, scorecard.StatusWarning},
		{-31 * time.Second, scorecard.StatusWarning},
		{30*time.Second + 50*time.Millisecond, scorecard.StatusPass}, // within the round trip's uncertainty
	}
	for _, c := range cases {
		db := t0.Add(rtt / 2).Add(c.offset)
		if r, _ := decideClock(t0, db, t0.Add(rtt)); r.Status != c.want {
			t.Errorf("offset %s: %s (%s)", c.offset, r.Status, r.Detail)
		}
	}
}

// Every code a decision function can return has a German sentence that fits
// the values.
func TestDatabaseChecksAreTranslated(t *testing.T) {
	now := time.Now()
	var results []struct {
		id string
		r  scorecard.Result
	}
	add := func(id string, r scorecard.Result) {
		results = append(results, struct {
			id string
			r  scorecard.Result
		}{id, r})
	}
	for _, s := range []string{"on", "off", "inprogress-on"} {
		add("db_checksums", must(decideChecksums(s)))
	}
	add("db_checksum_failures", must(decideChecksumFailures(checksumFacts{})))
	add("db_checksum_failures", must(decideChecksumFailures(checksumFacts{On: true})))
	add("db_checksum_failures", must(decideChecksumFailures(checksumFacts{On: true, Failures: 2, Last: &now})))
	add("db_collation", must(decideCollation(nil, 0)))
	add("db_collation", must(decideCollation(nil, 3)))
	add("db_collation", must(decideCollation([]collationMismatch{{"x", "1", "2"}}, 3)))
	for _, a := range []int64{1, ageWarn, ageFailing} {
		add("db_wraparound", must(decideWraparound(ageFacts{a, a})))
	}
	add("db_transactions", must(decideTransactions(txFacts{})))
	add("db_transactions", must(decideTransactions(txFacts{OldestOpen: 2 * time.Hour})))
	add("db_transactions", must(decideTransactions(txFacts{OldestPrepared: 2 * time.Hour, Prepared: 1})))
	add("db_replication_slots", must(decideReplicationSlots(nil)))
	add("db_replication_slots", must(decideReplicationSlots([]string{"s"})))
	ep := dbEndpoint{Hosts: []string{"h"}, SSLMode: "prefer"}
	for _, c := range []hostClass{hostLocal, hostPrivate, hostPublic} {
		add("db_tls", must(decideTLS(ep, []hostClass{c})))
	}
	add("db_tls", must(decideTLS(dbEndpoint{Hosts: []string{"h"}, SSLMode: "verify-full"}, []hostClass{hostPublic})))
	t0 := time.Now()
	add("db_clock", must(decideClock(t0, t0, t0)))
	add("db_clock", must(decideClock(t0, t0.Add(time.Minute), t0)))
	add("db_clock", must(decideClock(t0, t0.Add(-time.Minute), t0)))

	for _, c := range DatabaseChecks() {
		if _, ok := germanTitle(c.ID); !ok {
			t.Errorf("%s has no German title", c.ID)
		}
		if c.Title == "" || c.Why == "" || (c.Fix.Section == "" && c.Fix.Setting == "") {
			t.Errorf("%s needs title, reason and fix", c.ID)
		}
	}
	for _, x := range results {
		row := scorecard.ScorecardRow{ID: x.id, Code: x.r.Code, Detail: x.r.Detail, Args: x.r.Args}
		de := adminScorecard().Localize([]scorecard.ScorecardRow{row}, "de")[0].Detail
		if de == x.r.Detail || strings.Contains(de, "%!") {
			t.Errorf("%s/%s: German %q (English %q)", x.id, x.r.Code, de, x.r.Detail)
		}
	}
}

func must(r scorecard.Result, _ error) scorecard.Result { return r }

// The checks against the real database: every check answers, none is an
// error, and a healthy test database is not failing.
func TestDatabaseChecksAgainstTheRealDatabase(t *testing.T) {
	c := newCard(t)
	sc := scorecard.New()
	for _, ch := range DatabaseChecks() {
		sc.Add(ch)
	}
	rows := sc.Evaluate(context.Background(), c.Env)
	if len(rows) != 8 {
		t.Fatalf("%d rows", len(rows))
	}
	for _, r := range rows {
		if r.Code == "error" || r.Detail == "" {
			t.Errorf("%s: %s/%s %s", r.ID, r.Status, r.Code, r.Detail)
		}
		t.Logf("%s: %s/%s %s", r.ID, r.Status, r.Code, r.Detail)
	}
	byID := map[string]scorecard.ScorecardRow{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	if r := byID["db_wraparound"]; r.Status != scorecard.StatusPass {
		t.Errorf("wraparound: %+v", r)
	}
	if r := byID["db_clock"]; r.Status != scorecard.StatusPass {
		t.Errorf("clock: %+v", r)
	}
	if r := byID["db_tls"]; r.Status != scorecard.StatusPass { // the test database is on loopback
		t.Errorf("tls: %+v", r)
	}
	if r := byID["db_replication_slots"]; r.Status != scorecard.StatusPass {
		t.Errorf("slots: %+v", r)
	}
	// The data_checksums setting is whatever the server was initialised with.
	var on string
	if err := c.Pool.QueryRow(context.Background(), `SELECT current_setting('data_checksums')`).Scan(&on); err != nil {
		t.Fatal(err)
	}
	if (on == "on") != (byID["db_checksums"].Status == scorecard.StatusPass) {
		t.Errorf("checksums %q but row %+v", on, byID["db_checksums"])
	}
}

func TestChecksumFailureAlertIsRaisedAndCleared(t *testing.T) {
	c := newCard(t)
	ctx := context.Background()
	ops, _, _ := alertOps(t, c)
	failing := true
	ops.scorecard = scorecard.New()
	ops.scorecard.Add(scorecard.Check{ID: "db_checksum_failures", Title: "t", Why: "w", Run: func(context.Context, *scorecard.CheckEnv) (scorecard.Result, error) {
		if failing {
			return decideChecksumFailures(checksumFacts{On: true, Failures: 4})
		}
		return decideChecksumFailures(checksumFacts{On: true})
	}})
	open := func() []alerts.Alert {
		ov, err := ops.alerts.List(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		var out []alerts.Alert
		for _, a := range ov.Open {
			if a.Key == KeyChecksumFailures {
				out = append(out, a)
			}
		}
		return out
	}
	tick := func() {
		t.Helper()
		if err := ops.alertFailing(ctx, ops.scorecard.Evaluate(ctx, c.Env)); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	got := open()
	if len(got) != 1 || got[0].Severity != alerts.SeverityCritical {
		t.Fatalf("open alerts: %+v", got)
	}
	tick() // idempotent
	if len(open()) != 1 {
		t.Fatal("raised twice")
	}
	failing = false
	tick()
	if len(open()) != 0 {
		t.Fatal("not cleared")
	}
}
