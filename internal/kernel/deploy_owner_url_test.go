package kernel

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// M5 review S1: no shipped setup gives `deskdb serve` the owner role's URL,
// and each one runs `deskdb maintain` with it.
func TestShippedSetupsKeepTheOwnerURLFromServe(t *testing.T) {
	read := func(p string) string {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	compose := read("../../deploy/compose.yml")
	services := regexp.MustCompile(`(?m)^  ([a-z-]+):\n`).FindAllStringSubmatchIndex(compose, -1)
	blocks := map[string]string{}
	for i, m := range services {
		end := len(compose)
		if i+1 < len(services) {
			end = services[i+1][0]
		}
		blocks[compose[m[2]:m[3]]] = compose[m[0]:end]
	}
	if serve, ok := blocks["deskdb"]; !ok || strings.Contains(serve, "DESKDB_OWNER_DATABASE_URL:") {
		t.Errorf("compose.yml: the deskdb service holds the owner URL (or is missing)")
	}
	maintain := blocks["deskdb-maintain"]
	if !strings.Contains(maintain, "DESKDB_OWNER_DATABASE_URL:") || !strings.Contains(maintain, `command: ["maintain"]`) {
		t.Errorf("compose.yml: no deskdb-maintain service with the owner URL:\n%s", maintain)
	}
	if !strings.Contains(maintain, "DESKDB_DATABASE_URL: postgres://deskdb_app:") {
		t.Errorf("compose.yml: deskdb-maintain has no runtime-role URL for the restore drill:\n%s", maintain)
	}

	if env := read("../../deploy/systemd/deskdb.env.example"); regexp.MustCompile(`(?m)^DESKDB_OWNER_DATABASE_URL=`).MatchString(env) {
		t.Error("deskdb.env.example, which both units read, sets the owner URL")
	}
	if env := read("../../deploy/systemd/maintain.env.example"); !regexp.MustCompile(`(?m)^DESKDB_OWNER_DATABASE_URL=`).MatchString(env) {
		t.Error("maintain.env.example does not set the owner URL")
	}
	if unit := regexp.MustCompile(`(?m)^#.*$`).ReplaceAllString(read("../../deploy/systemd/deskdb.service"), ""); strings.Contains(unit, "maintain.env") || strings.Contains(unit, "migrate") {
		t.Error("deskdb.service reads the owner's env file or migrates")
	}
	if unit := read("../../deploy/systemd/deskdb-maintain.service"); !strings.Contains(unit, "EnvironmentFile=/etc/deskdb/maintain.env") || !strings.Contains(unit, "ExecStart=/usr/local/bin/deskdb maintain") {
		t.Error("deskdb-maintain.service does not run maintain with its env file")
	}

	entry := read("../../deploy/aio-entrypoint.sh")
	if !strings.Contains(entry, "env -u DESKDB_OWNER_DATABASE_URL /usr/local/bin/deskdb serve &") || !strings.Contains(entry, "/usr/local/bin/deskdb maintain &") {
		t.Error("aio-entrypoint.sh: serve must start without the owner URL, and maintain must start")
	}
	if wrapper := read("../../deploy/aio-deskdb.sh"); !regexp.MustCompile(`serve \| doctor\) unset DESKDB_OWNER_DATABASE_URL`).MatchString(wrapper) {
		t.Error("aio-deskdb.sh reads roles.env and must drop the owner URL again for serve")
	}
}
