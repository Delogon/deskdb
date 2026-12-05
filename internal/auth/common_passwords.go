package auth

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed" // the block list below
	"strings"
)

// commonPasswordsGz is the block list of common passwords (M5-S11): 29,951
// entries of at least 12 characters, lower-case, one per line, gzip-compressed
// (about 160 KB in the binary). They are the passwords of at least the policy's
// minimum length among the one million most used in the SecLists collection
// (Passwords/Common-Credentials/Pwdb_top-1000000.txt, MIT licence, (c) 2018
// Daniel Miessler). scripts/gen-common-passwords.mjs rebuilds the file.
//
//go:embed common_passwords.txt.gz
var commonPasswordsGz []byte

// IsCommonPassword reports whether the password is on the block list, in any
// capitalisation. The list is read from the compressed bytes on each call and
// not kept in memory: a password is set rarely, and a scan takes a few
// milliseconds, which is cheaper than holding the list for the idle budget.
func IsCommonPassword(password string) bool {
	key := strings.ToLower(strings.TrimSpace(password))
	if key == "" {
		return false
	}
	zr, err := gzip.NewReader(bytes.NewReader(commonPasswordsGz))
	if err != nil {
		return false
	}
	defer func() { _ = zr.Close() }()
	sc := bufio.NewScanner(zr)
	for sc.Scan() {
		if sc.Text() == key {
			return true
		}
	}
	return false
}
