package kernel

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestEveryProfileHasPostgresSettingsAndHeadroom(t *testing.T) {
	for p, l := range profileLimits {
		if l.ImportBatchSize < 1 {
			t.Errorf("%s: no import batch size", p)
		}
		if got := PostgresMaxConnections(p); got < int(l.DBPoolSize)+ConnectionHeadroom {
			t.Errorf("%s: suggested max_connections %d below pool %d plus headroom", p, got, l.DBPoolSize)
		}
		for _, want := range []string{"shared_buffers", "work_mem", "maintenance_work_mem", "effective_cache_size",
			"max_connections", "max_wal_size", "autovacuum"} {
			if !strings.Contains(PostgresConf(p, ""), want+" = ") {
				t.Errorf("%s: conf lacks %s", p, want)
			}
		}
	}
}

func TestBestWALCompression(t *testing.T) {
	for _, c := range []struct {
		vals []string
		want string
	}{
		{[]string{"pglz", "lz4", "zstd", "on", "off"}, "zstd"},
		{[]string{"pglz", "lz4", "on", "off"}, "lz4"},
		{[]string{"pglz", "on", "off"}, "pglz"},
		{[]string{"on", "off"}, "on"},
		{nil, "on"},
	} {
		if got := BestWALCompression(c.vals); got != c.want {
			t.Errorf("%v: got %s, want %s", c.vals, got, c.want)
		}
	}
}

func TestPiHasLongerCheckpointTimeoutAndEveryProfileCompressesWAL(t *testing.T) {
	has := func(p Profile, name string) (string, bool) {
		for _, s := range PostgresSettings(p, "lz4") {
			if s.Name == name {
				return s.Value, true
			}
		}
		return "", false
	}
	if v, _ := has(ProfilePi, "checkpoint_timeout"); v != "15min" {
		t.Errorf("pi checkpoint_timeout = %q", v)
	}
	for _, p := range []Profile{ProfilePi, ProfileMini, ProfileStandard} {
		if v, _ := has(p, "wal_compression"); v != "lz4" {
			t.Errorf("%s wal_compression = %q", p, v)
		}
		if _, ok := has(p, "io_workers"); ok {
			t.Errorf("%s sets io_workers, which PostgreSQL 19 removed", p)
		}
	}
}

// The entrypoint of the all-in-one image carries a built-in copy of the pi
// settings for the case that `deskdb config --postgres` fails. It must not
// drift from the real thing.
func TestAIOEntrypointFallbackEqualsPiProfile(t *testing.T) {
	src, err := os.ReadFile("../../deploy/aio-entrypoint.sh")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)<<'SETTINGS'\n(.*?)\nSETTINGS\n`).FindSubmatch(src)
	if m == nil {
		t.Fatal("no SETTINGS heredoc in aio-entrypoint.sh")
	}
	var want []string
	for _, s := range PostgresSettings(ProfilePi, "") {
		want = append(want, s.Name+"="+s.Value)
	}
	if got := strings.Split(string(m[1]), "\n"); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("fallback in aio-entrypoint.sh differs from the pi profile.\nscript:\n%s\nprofile:\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The memory limits of the compose files must match the budgets of the table
// in docs/PROFILES.md (standard for compose.yml, the pi sum for compose.aio.yml).
func TestComposeMemoryLimitsMatchProfileTable(t *testing.T) {
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	docs := read("../../docs/PROFILES.md")
	if !strings.Contains(docs, "| PostgreSQL memory budget | 150 MB resident | 600 MB | 3 GB |") ||
		!strings.Contains(docs, "| Server idle memory budget | 57 MB resident | 100 MB (not enforced) | 250 MB (not enforced) |") {
		t.Fatal("the memory budget rows of docs/PROFILES.md changed: check the container ceilings and this test")
	}
	compose := read("../../deploy/compose.yml")
	for _, want := range []string{"POSTGRES_MEM_LIMIT:-4g", "DESKDB_MEM_LIMIT:-1g", "stop_grace_period: 60s"} {
		if !strings.Contains(compose, want) {
			t.Errorf("deploy/compose.yml lacks %q", want)
		}
	}
	if !strings.Contains(read("../../deploy/compose.aio.yml"), "DESKDB_MEM_LIMIT:-512m") {
		t.Error("deploy/compose.aio.yml lacks the 512m ceiling of the container memory table")
	}
}

// Statement logging must not write bind parameters, which hold personal values
// and the keys of pseudonym codes (docs/SQL.md, "Logging").
func TestDeployedPostgresDoesNotLogBindParameters(t *testing.T) {
	for _, p := range []string{"../../deploy/compose.yml", "../../deploy/aio-entrypoint.sh"} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"log_parameter_max_length=0", "log_parameter_max_length_on_error=0"} {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s does not set %s", p, want)
			}
		}
	}
}

// M7 review C8: a restore and the restore drill run in one transaction and
// lock every table, index and partition they create; the scale rig measured
// up to 1,662 in one session (docs/SCALE.md, "Locks"). Every profile's lock
// table has room for that twice over, so the drill fits next to the app's own
// sessions.
func TestEveryProfileLockTableHoldsARestore(t *testing.T) {
	const restoreLocks = 1700
	for p := range profileLimits {
		locks := 64 // PostgreSQL's default
		for _, s := range PostgresSettings(p, "") {
			if s.Name == "max_locks_per_transaction" {
				n, err := strconv.Atoi(s.Value)
				if err != nil {
					t.Fatalf("%s: max_locks_per_transaction %q", p, s.Value)
				}
				locks = n
			}
		}
		if slots := locks * PostgresMaxConnections(p); slots < 2*restoreLocks {
			t.Errorf("%s: lock table of %d slots, want at least %d", p, slots, 2*restoreLocks)
		}
	}
}
