package admin

import "strings"

// germanTitle returns the German title of a built-in check.
func germanTitle(id string) (string, bool) {
	for _, c := range NewScorecard().Checks() {
		if c.ID == id && c.TitleDE != "" && c.WhyDE != "" {
			return c.TitleDE, true
		}
	}
	return "", false
}

// germanFinding returns the German finding "id/code" of a built-in check.
func germanFinding(key string) (Finding, bool) {
	id, code, _ := strings.Cut(key, "/")
	for _, c := range NewScorecard().Checks() {
		if c.ID == id {
			f, ok := c.FindingsDE[code]
			return f, ok
		}
	}
	return nil, false
}

func hasGermanFinding(key string) bool { _, ok := germanFinding(key); return ok }

func germanFindingOf(key string) Finding { f, _ := germanFinding(key); return f }
