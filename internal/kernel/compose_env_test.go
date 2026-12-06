package kernel

import (
	"os"
	"strings"
	"testing"
)

// A setting a compose file tells the operator to put in .env must be passed on
// to the container: compose hands over only the variables it lists.
func TestComposeFilesPassTheSettingsTheyAdvertise(t *testing.T) {
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for file, vars := range map[string][]string{
		"../../deploy/compose.aio.yml": {"DESKDB_TLS", "DESKDB_TLS_ADDR", "DESKDB_TLS_EMAIL"},
		"../../deploy/compose.yml":     {"DESKDB_PITR_SPOOL_CAP_BYTES"},
	} {
		text := read(file)
		for _, v := range vars {
			if !strings.Contains(text, "      "+v+": ${"+v+":-") {
				t.Errorf("%s does not pass %s to the container", file, v)
			}
		}
	}
}
