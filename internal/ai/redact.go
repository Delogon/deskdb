package ai

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Redactor replaces what looks like contact or account data with
// placeholders and puts the originals back into the answer. The same value
// always gets the same placeholder within one Redactor, so the model can
// refer to it twice. A Redactor is for one call and not safe for concurrent
// use.
type Redactor struct {
	byValue map[string]string
	byHold  map[string]string
	counts  map[string]int
	keep    []string
}

// NewRedactor returns an empty redactor.
func NewRedactor() *Redactor {
	return &Redactor{byValue: map[string]string{}, byHold: map[string]string{}, counts: map[string]int{}}
}

var (
	emailRE = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9\-]+(?:\.[A-Za-z0-9\-]+)*\.[A-Za-z]{2,}`)
	// Two letters, two check digits and groups of letters and digits, at
	// most 34 characters in all (the IBAN length limit).
	ibanRE = regexp.MustCompile(`\b[A-Z]{2}\d{2}(?: ?[A-Z0-9]{3,4}){2,8}\b`)
	// International numbers start with + or 00; national ones with a single
	// 0 and need more digits, so that dates are left alone.
	intlPhoneRE = regexp.MustCompile(`(?:\+|\b00)\d[\d ()./\-]{5,}\d`)
	natPhoneRE  = regexp.MustCompile(`\b0\d[\d ()./\-]{7,}\d`)
	digitsRE    = regexp.MustCompile(`\d{9,}`)
)

// minKeep is the shortest value Keep protects: no pattern redaction acts on
// anything shorter (the shortest e-mail address has six characters).
const minKeep = 6

// Keep names values that Text leaves exactly as they are. A workspace that
// allows personal data for the AI provider uses it for the values of flagged
// fields: redacting them would defeat the purpose, while everything else in
// the text is still redacted.
func (r *Redactor) Keep(values ...string) {
	for _, v := range values {
		if len(v) >= minKeep && !slices.Contains(r.keep, v) {
			r.keep = append(r.keep, v)
		}
	}
	// Longer values first, so one that contains another is protected whole.
	slices.SortStableFunc(r.keep, func(a, b string) int { return len(b) - len(a) })
}

func keepMark(i int) string { return fmt.Sprintf("\x00K%d\x00", i) }

// Text redacts one string.
func (r *Redactor) Text(s string) string {
	if s == "" {
		return s
	}
	var held []int
	for i, v := range r.keep {
		if strings.Contains(s, v) {
			s = strings.ReplaceAll(s, v, keepMark(i))
			held = append(held, i)
		}
	}
	return r.unkeep(r.redact(s), held)
}

func (r *Redactor) unkeep(s string, held []int) string {
	for _, i := range held {
		s = strings.ReplaceAll(s, keepMark(i), r.keep[i])
	}
	return s
}

func (r *Redactor) redact(s string) string {
	s = emailRE.ReplaceAllStringFunc(s, func(m string) string { return r.hold("EMAIL", m) })
	s = ibanRE.ReplaceAllStringFunc(s, func(m string) string {
		n := len(strings.ReplaceAll(m, " ", ""))
		if n < 15 || n > 34 {
			return m
		}
		return r.hold("IBAN", m)
	})
	s = intlPhoneRE.ReplaceAllStringFunc(s, func(m string) string {
		if digitCount(m) < 7 {
			return m
		}
		return r.hold("PHONE", m)
	})
	s = natPhoneRE.ReplaceAllStringFunc(s, func(m string) string {
		if digitCount(m) < 9 {
			return m
		}
		return r.hold("PHONE", m)
	})
	s = digitsRE.ReplaceAllStringFunc(s, func(m string) string { return r.hold("NUMBER", m) })
	return s
}

func digitCount(s string) int {
	n := 0
	for _, c := range s {
		if c >= '0' && c <= '9' {
			n++
		}
	}
	return n
}

func (r *Redactor) hold(kind, value string) string {
	if h, ok := r.byValue[kind+"\x00"+value]; ok {
		return h
	}
	r.counts[kind]++
	h := fmt.Sprintf("[%s_%d]", kind, r.counts[kind])
	r.byValue[kind+"\x00"+value] = h
	r.byHold[h] = value
	return h
}

// Restore puts the originals back where an answer repeats a placeholder.
func (r *Redactor) Restore(s string) string {
	if len(r.byHold) == 0 || !strings.Contains(s, "[") {
		return s
	}
	for h, v := range r.byHold {
		s = strings.ReplaceAll(s, h, v)
	}
	return s
}

// Count is how many distinct values were replaced.
func (r *Redactor) Count() int { return len(r.byHold) }
