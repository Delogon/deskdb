package pgconn

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
)

// The example of RFC 7677, section 3: the server signature made from the
// ServerKey of the verifier must be the one in the RFC, and the client proof
// must match the StoredKey.
func TestTheVerifierFollowsRFC7677(t *testing.T) {
	salt, _ := base64.StdEncoding.DecodeString("W22ZaJ0SNY7soEsUEjb6gQ==")
	v, err := scramVerifier("pencil", salt, 4096)
	if err != nil {
		t.Fatal(err)
	}
	rest, ok := strings.CutPrefix(v, "SCRAM-SHA-256$4096:W22ZaJ0SNY7soEsUEjb6gQ==$")
	if !ok {
		t.Fatalf("verifier %s", v)
	}
	storedText, serverText, _ := strings.Cut(rest, ":")
	stored, _ := base64.StdEncoding.DecodeString(storedText)
	server, _ := base64.StdEncoding.DecodeString(serverText)
	const nonce = "rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0"
	auth := "n=user,r=rOprNGfwEbeRWgbNEkqO,r=" + nonce + ",s=W22ZaJ0SNY7soEsUEjb6gQ==,i=4096,c=biws,r=" + nonce
	sign := func(key []byte) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(auth))
		return h.Sum(nil)
	}
	if got := base64.StdEncoding.EncodeToString(sign(server)); got != "6rriTRBi23WpRR/wtup+mMhUZUn/dB5nLTJRsjl95G4=" {
		t.Errorf("server signature %s", got)
	}
	proof, _ := base64.StdEncoding.DecodeString("dHzbZapWIk4jUhN+Ute9ytag9zjfMHgsqmmiz7AndVQ=")
	sig := sign(stored)
	key := make([]byte, len(proof))
	for i := range proof {
		key[i] = proof[i] ^ sig[i]
	}
	if sum := sha256.Sum256(key); !hmac.Equal(sum[:], stored) {
		t.Error("the client proof of the RFC does not match the stored key")
	}
}

func TestPasswordsAreLongAndSaltedAnew(t *testing.T) {
	p, v1, err := newCredentials()
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := base64.RawURLEncoding.DecodeString(p); err != nil || len(raw) != 32 {
		t.Fatalf("password %q: %d bytes, %v", p, len(raw), err)
	}
	v2, _ := verifier(p)
	if v1 == v2 || !verifierRE.MatchString(v1) || strings.Contains(v1, p) {
		t.Fatalf("verifiers %s and %s", v1, v2)
	}
	if got := safeText("ERROR: near " + v1 + " here"); got != "ERROR: near [verifier] here" {
		t.Errorf("safeText = %q", got)
	}
}

func TestNames(t *testing.T) {
	for _, k := range []Kind{KindRead, KindApp} {
		seen := map[string]bool{}
		for range 100 {
			n, err := newRoleName(k)
			if err != nil {
				t.Fatal(err)
			}
			if got, ok := KindOfRole(n); !ok || got != k || seen[n] {
				t.Fatalf("role %q: %v %v", n, got, ok)
			}
			seen[n] = true
		}
	}
	if _, err := newRoleName("other"); err == nil {
		t.Error("a role name for an unknown kind")
	}
	for _, bad := range []string{
		"", "deskdb_app", "deskdb_owner", "deskdb_c_", "deskdb_c_abcdefghijk", "deskdb_c_abcdefghijklm", "deskdb_c_ABCDEFGHIJKL",
		"deskdb_c_abcdefghijk1", "deskdb_c_abcdefghijkl\n", "deskdb_x_abcdefghijkl", `deskdb_c_abcdefghij";`, "postgres",
	} {
		if _, ok := KindOfRole(bad); ok {
			t.Errorf("%q passes as a login", bad)
		}
		if SchemaOf(bad) != "" {
			t.Errorf("%q has a schema", bad)
		}
	}
	if got := SchemaOf("deskdb_c_abcdefghijkl"); got != "c_abcdefghijkl" {
		t.Errorf("schema %q", got)
	}
	if SchemaOf("deskdb_a_abcdefghijkl") != "" {
		t.Error("an app login has a schema")
	}
	for slug, ok := range map[string]bool{
		"shop": true, "a": true, "shop_2": true, "a" + strings.Repeat("b", 40): true,
		"": false, "2shop": false, "Shop": false, "shop-2": false, "_x": false, "a" + strings.Repeat("b", 41): false, "x\n": false, `x"`: false, "ü": false,
	} {
		name, err := DatabaseName(slug)
		if (err == nil) != ok || ok && (name != "app_"+slug || !ValidDatabase(name)) {
			t.Errorf("slug %q: %q %v", slug, name, err)
		}
	}
}

// The server can write any row, so the process that makes roles checks it.
func TestARowThatDeskDBDidNotWriteIsRefused(t *testing.T) {
	good := Login{Kind: KindRead, Role: "deskdb_c_abcdefghijkl", ConnLimit: 3}
	app := Login{Kind: KindApp, Role: "deskdb_a_abcdefghijkl", Database: "app_shop", ConnLimit: 3}
	for _, l := range []Login{good, app} {
		if err := l.validate(); err != nil {
			t.Fatal(err)
		}
	}
	for name, change := range map[string]func(l *Login){
		"DeskDB's own role":  func(l *Login) { l.Role = "deskdb_app" },
		"the other kind":     func(l *Login) { l.Kind = KindApp },
		"a database":         func(l *Login) { l.Database = "app_shop" },
		"no limit":           func(l *Login) { l.ConnLimit = -1 },
		"a huge limit":       func(l *Login) { l.ConnLimit = 100000 },
		"SQL as a verifier":  func(l *Login) { l.verifier = "x' SUPERUSER --" },
		"a verifier and SQL": func(l *Login) { l.verifier, _ = verifier("x"); l.verifier += "' SUPERUSER --" },
	} {
		l := good
		change(&l)
		if l.validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	for _, d := range []string{"", "deskdb", "postgres", "app_X"} {
		l := app
		l.Database = d
		if l.validate() == nil {
			t.Errorf("the database %q was accepted", d)
		}
	}
}

func TestTemporaryFilesOfAnAppLogin(t *testing.T) {
	const gb = 1 << 30
	for _, c := range []struct {
		limit, size int64
		want        string
	}{
		{0, 0, "16GB"}, {0, 10 * gb, "16GB"}, {0, 17 * gb, "32GB"}, {1 << 20, 0, "4GB"}, {4 * gb, 0, "4GB"}, {4*gb + 1, 0, "8GB"},
		{5 * gb, 20 * gb, "32GB"}, {1 << 50, 0, "1024GB"},
	} {
		if got := appTempFiles(c.limit, c.size); got != c.want {
			t.Errorf("limit %d, size %d: %s, want %s", c.limit, c.size, got, c.want)
		}
	}
}
