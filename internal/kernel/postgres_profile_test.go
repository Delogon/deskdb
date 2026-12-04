package kernel

import (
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
			if !strings.Contains(PostgresConf(p), want+" = ") {
				t.Errorf("%s: conf lacks %s", p, want)
			}
		}
	}
}
