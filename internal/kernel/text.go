package kernel

import "unicode/utf8"

// ClipBytes cuts s to at most n bytes without splitting a UTF-8 sequence.
// Use it for storage limits counted in bytes: PostgreSQL refuses text that
// ends in half a character.
func ClipBytes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// ClipRunes cuts s to at most n characters. With ellipsis, a cut string ends
// in "…", which counts as one of the n characters.
func ClipRunes(s string, n int, ellipsis bool) string {
	if n <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	if ellipsis {
		n--
	}
	i := 0
	for pos := range s {
		if i == n {
			s = s[:pos]
			break
		}
		i++
	}
	if ellipsis {
		s += "…"
	}
	return s
}
