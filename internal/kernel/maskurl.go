package kernel

import (
	"net/url"
	"strings"
)

// redacted stands in for a secret in a displayed URL.
const redacted = "REDACTED"

// maskedQueryKeys are the connection parameters of a database URL that hold a
// secret (libpq).
var maskedQueryKeys = map[string]bool{"password": true, "sslpassword": true}

// MaskDatabaseURL hides the secrets of a database URL wherever it is shown:
// the password in the user information and the password and sslpassword
// query parameters. A value that cannot be read as a URL is hidden whole.
func MaskDatabaseURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "****"
	}
	if u.User != nil {
		if _, ok := u.User.Password(); ok {
			u.User = url.UserPassword(u.User.Username(), redacted)
		}
	}
	if u.RawQuery != "" {
		q, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return "****"
		}
		for key := range q {
			if maskedQueryKeys[strings.ToLower(key)] {
				q[key] = []string{redacted}
			}
		}
		u.RawQuery = q.Encode()
	}
	return u.String()
}
