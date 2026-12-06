package audit

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestPersonalEventsNeverCarryValues reads the code that records the personal
// data actions and checks that the detail keys it passes can never hold a
// value of a record: a flag change says how many people it hides the field
// from, and nothing else (M6-A19).
func TestPersonalEventsNeverCarryValues(t *testing.T) {
	forbidden := regexp.MustCompile(`(?i)value|old|new|content|label`)
	call := regexp.MustCompile(`(?s)audit\.Personal\w+.{0,300}?map\[string\]any\{([^}]*)\}`)
	key := regexp.MustCompile(`"([A-Za-z_]+)"\s*:`)
	found := 0
	err := filepath.Walk("..", func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range call.FindAllStringSubmatch(string(src), -1) {
			found++
			for _, k := range key.FindAllStringSubmatch(m[1], -1) {
				if forbidden.MatchString(k[1]) {
					t.Errorf("%s records a personal data event with the detail key %q", path, k[1])
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found < 6 {
		t.Fatal("no personal data event was found in the code: the test needs updating")
	}
}
