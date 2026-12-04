// Package csp holds the pieces of the Content Security Policy that several
// packages share: the hash of a fixed stylesheet and the report address.
package csp

import (
	"crypto/sha256"
	"encoding/base64"
)

// ReportPath is where browsers send violation reports. The httpx package
// serves it, rate limited, and logs each report at warn level.
const ReportPath = "/csp-report"

// StyleHash is the style-src source that allows exactly the inline <style>
// element whose text is css, so a page needs no 'unsafe-inline'. The text must
// be byte for byte what the page carries between the tags.
func StyleHash(css string) string {
	sum := sha256.Sum256([]byte(css))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}
