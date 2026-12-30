package pgconn

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBudgetRefusesWithTheNumbers(t *testing.T) {
	b := Budget{Max: 40, Server: 10, Maintain: 6, Own: 3, Reserved: 3, Used: 15}
	if b.Needed() != 22 || b.Room() != 18 {
		t.Fatalf("needed %d, room %d", b.Needed(), b.Room())
	}
	if err := b.refuse(3); err != nil {
		t.Fatalf("what fits exactly: %v", err)
	}
	err := b.refuse(4)
	if err == nil {
		t.Fatal("too many were allowed")
	}
	for _, want := range []string{"4 more", "max_connections is 40", "needs 22", "18 together", "15 are given out"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q is not in %q", want, err)
		}
	}
	// Lowering a limit is never refused, even when too much is given out.
	b.Used = 100
	if err := b.refuse(-5); err != nil {
		t.Fatal(err)
	}
	if small := (Budget{Max: 10, Server: 20}); small.Room() != 0 || small.refuse(1) == nil {
		t.Fatal("a server with no room gave some")
	}
}

func TestJudgeHBA(t *testing.T) {
	rule := func(typ, address, method string, edit ...func(*hbaRule)) hbaRule {
		r := hbaRule{Line: 1, Type: typ, Address: address, Method: method, Logins: true, Databases: true}
		for _, f := range edit {
			f(&r)
		}
		return r
	}
	all := func(r *hbaRule) { r.AllUsers, r.AllDatabase = true, true }
	notLogins := func(r *hbaRule) { r.Logins = false }
	noTLSRefused := rule("hostnossl", "all", "reject", all)
	rest := rule("host", "all", "reject", all)
	for name, tc := range map[string]struct {
		rules []hbaRule
		want  []string // a part of each problem
	}{
		"the shipped rules": {rules: []hbaRule{
			rule("local", "", "trust", all), noTLSRefused,
			rule("host", "172.30.97.0", "reject", notLogins),
			rule("hostssl", "samenet", "scram-sha-256", notLogins),
			rule("hostssl", "all", "scram-sha-256"), rest,
		}},
		"loopback is not the endpoint": {rules: []hbaRule{
			rule("host", "127.0.0.1", "trust", all, func(r *hbaRule) { r.Netmask = "255.255.255.255" }),
			rule("host", "::1", "md5", all), rule("host", "samehost", "trust", all),
		}},
		"without TLS":                 {rules: []hbaRule{rule("host", "all", "scram-sha-256")}, want: []string{"without TLS"}},
		"without SCRAM":               {rules: []hbaRule{rule("hostssl", "10.0.0.0", "md5")}, want: []string{"with md5"}},
		"both":                        {rules: []hbaRule{rule("hostnossl", "all", "trust")}, want: []string{"without TLS and with trust"}},
		"after the reject":            {rules: []hbaRule{rest, rule("host", "all", "trust", all)}},
		"TLS only by an earlier line": {rules: []hbaRule{noTLSRefused, rule("host", "all", "scram-sha-256")}},
		"a narrow reject hides nothing": {rules: []hbaRule{
			rule("hostnossl", "10.0.0.0", "reject", all), rule("host", "all", "scram-sha-256"),
		}, want: []string{"without TLS"}},
		"a line that cannot be read": {rules: []hbaRule{{Line: 7, Error: "invalid authentication method"}}, want: []string{"line 7 cannot be read"}},
	} {
		got := judgeHBA(tc.rules)
		if len(got) != len(tc.want) {
			t.Errorf("%s: %q", name, got)
			continue
		}
		for i := range got {
			if !strings.Contains(got[i], tc.want[i]) {
				t.Errorf("%s: %q does not say %q", name, got[i], tc.want[i])
			}
		}
	}
}

func TestAppSizeSamples(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	have := []sizeSample{{Day: "2026-01-01", Bytes: 1}, {Day: "2026-03-06", Bytes: 1000}}
	next, changed := addSample(have, now, 5000)
	want := []sizeSample{{Day: "2026-03-06", Bytes: 1000}, {Day: "2026-03-10", Bytes: 5000}}
	if !changed || !slices.Equal(next, want) {
		t.Fatalf("%v %v", changed, next)
	}
	if _, changed := addSample(next, now.Add(time.Hour), 9000); changed {
		t.Fatal("a second sample of one day")
	}
	if g := growthPerDay(next, now, 5000); g != 1000 {
		t.Fatalf("growth %d", g)
	}
	if growthPerDay(nil, now, 5) != 0 || growthPerDay(next[1:], now, 9000) != 0 {
		t.Fatal("growth without a day of history")
	}
}
