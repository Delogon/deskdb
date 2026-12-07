package kernel

import "strings"

// LangFromAccept returns "de" when the first English or German language of an
// Accept-Language value (or of a single language tag) is German, else "en".
// Languages other than the two DeskDB has texts in are skipped. It is the one
// parser of the header: a third language is added here.
func LangFromAccept(header string) string {
	for part := range strings.SplitSeq(header, ",") {
		tag, _, _ := strings.Cut(strings.TrimSpace(part), ";")
		base, _, _ := strings.Cut(strings.ToLower(tag), "-")
		switch base {
		case "de":
			return "de"
		case "en":
			return "en"
		}
	}
	return "en"
}
