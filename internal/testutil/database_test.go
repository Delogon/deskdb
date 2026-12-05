package testutil

import (
	"fmt"
	"testing"
)

func TestParseShard(t *testing.T) {
	for _, ok := range []string{"1/1", "2/4", "4/4"} {
		if _, _, err := parseShard(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "0/4", "5/4", "1/0", "a/b", "2", "2/4/1"} {
		if _, _, err := parseShard(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// Every test lands in exactly one shard, subtests with their parent, and no
// shard is left empty by a few hundred tests.
func TestShardOf(t *testing.T) {
	counts := make([]int, 4)
	for i := range 400 {
		name := fmt.Sprintf("TestSomething%d", i)
		s := shardOf(name, 4)
		if s < 1 || s > 4 {
			t.Fatalf("shard %d out of range", s)
		}
		if shardOf(name+"/sub_case", 4) != s {
			t.Fatalf("subtest of %s in another shard", name)
		}
		counts[s-1]++
	}
	for i, n := range counts {
		if n < 50 {
			t.Errorf("shard %d has %d of 400 tests: %v", i+1, n, counts)
		}
	}
}
