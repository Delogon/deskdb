package bigdata

import (
	"strings"
	"testing"
)

func TestPercentile(t *testing.T) {
	sorted := []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	for _, tc := range []struct {
		p    float64
		want float64
	}{{0.5, 5}, {0.95, 10}, {0, 1}, {1, 10}} {
		if got := percentile(sorted, tc.p); got != tc.want {
			t.Errorf("percentile(%v) = %v, want %v", tc.p, got, tc.want)
		}
	}
	if percentile(nil, 0.5) != 0 {
		t.Error("percentile of nothing is not 0")
	}
}

func TestLimits(t *testing.T) {
	limits, err := ParseLimits("# comment\n\nlist/ 500\ncount/all 2000\n")
	if err != nil || len(limits) != 2 {
		t.Fatalf("ParseLimits: %v %v", limits, err)
	}
	for _, bad := range []string{"list/", "list/ abc", "list/ -1"} {
		if _, err := ParseLimits(bad); err == nil {
			t.Errorf("ParseLimits(%q) accepted it", bad)
		}
	}
	rep := &Report{Results: []Result{
		{Op: "list/default/first", Status: "ok", MedianMs: 100},
		{Op: "list/name asc/deep", Status: "ok", MedianMs: 900},
		{Op: "count/all", Status: "ok", MedianMs: 1000},
		{Op: "export/csv", Status: "failed", Error: "boom"},
	}}
	bad := rep.Check(limits)
	if len(bad) != 2 || !strings.Contains(bad[0], "list/name asc/deep") || !strings.Contains(bad[1], "export/csv") {
		t.Errorf("Check = %v", bad)
	}
}

func TestIDsAreOrderedAndStable(t *testing.T) {
	a, b := idString(1, saltOrders, 5), idString(1, saltOrders, 6)
	if a >= b {
		t.Errorf("ids do not increase with the index: %s %s", a, b)
	}
	if a != idString(1, saltOrders, 5) || a == idString(2, saltOrders, 5) {
		t.Errorf("ids are not a function of the seed and the index")
	}
	if a[14] != '7' {
		t.Errorf("%s is not a version 7 UUID", a)
	}
}

func TestLimitsMinimumRateAndMemory(t *testing.T) {
	limits, err := ParseLimits("min ingest/ 2000\nmaxmb memory/idle 54\nskipme/ 10\n")
	if err != nil || len(limits) != 3 || !limits[0].Min || !limits[1].MaxRSS {
		t.Fatalf("ParseLimits: %+v %v", limits, err)
	}
	rep := &Report{Results: []Result{
		{Op: "ingest/throughput", Status: "ok", MedianMs: 1, PerSecond: 1500},
		{Op: "memory/idle", Status: "ok", PeakRSSMB: 60},
		{Op: "skipme/x", Status: "skipped", MedianMs: 99999},
	}}
	bad := rep.Check(limits)
	if len(bad) != 2 || !strings.Contains(bad[0], "ingest/throughput") || !strings.Contains(bad[1], "memory/idle") {
		t.Errorf("Check = %v", bad)
	}
	rep.Results[0].PerSecond, rep.Results[1].PeakRSSMB = 3000, 50
	if bad := rep.Check(limits); len(bad) != 0 {
		t.Errorf("Check = %v", bad)
	}
}

func TestLimitPatternWithStar(t *testing.T) {
	limits, err := ParseLimits("heavy/*/first page 600\n")
	if err != nil {
		t.Fatal(err)
	}
	rep := &Report{Results: []Result{
		{Op: "heavy/index build/first page", Status: "ok", MedianMs: 700},
		{Op: "heavy/index build", Status: "ok", MedianMs: 90000},
	}}
	if bad := rep.Check(limits); len(bad) != 1 || !strings.Contains(bad[0], "heavy/index build/first page") {
		t.Errorf("Check = %v", bad)
	}
}

func TestCheckLeavesRefusedAndSkippedAlone(t *testing.T) {
	limits, _ := ParseLimits("search/ 100\n")
	rep := &Report{Results: []Result{
		{Op: "search/table/x", Status: "refused", Error: "503 slow-list"},
		{Op: "search/base/x", Status: "skipped"},
	}}
	if bad := rep.Check(limits); len(bad) != 0 {
		t.Errorf("Check = %v", bad)
	}
}
