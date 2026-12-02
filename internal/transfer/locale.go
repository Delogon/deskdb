package transfer

import (
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// LocaleSettings controls how text cells are interpreted during import and
// formatted during CSV export.
type LocaleSettings struct {
	Locale           string // "en" or "de"
	DecimalSeparator string // "." or ","
	DateOrder        string // "ymd", "dmy", or "mdy"
}

// ParsedNumber holds an exact normalized decimal string (using '.' as decimal
// point, never passed through float64) along with formatting hints for type
// inference.
type ParsedNumber struct {
	Canonical    string // exact canonical number literal, e.g. "1234.56" or "-42"
	IsInteger    bool
	FractionLen  int
	HasCurrency  bool
	CurrencyCode string
	HasPercent   bool
	LeadingZero  bool // e.g. "01067" (avoid inferring postal codes as numbers)
}

var (
	errNotNumber   = errors.New("not a valid number")
	errNotDate     = errors.New("not a valid date")
	errNotDateTime = errors.New("not a valid date and time")
	errNotBoolean  = errors.New("not a valid checkbox value")

	deStrictPattern   = regexp.MustCompile(`^[+-]?(?:\d{1,3}(?:\.\d{3})+,\d+|\d+,\d+|\d{1,3}(?:\.\d{3})+)$`)
	enStrictPattern   = regexp.MustCompile(`^[+-]?(?:\d{1,3}(?:,\d{3})+\.\d+|\d+\.\d+|\d{1,3}(?:,\d{3})+)$`)
	plainIntPattern   = regexp.MustCompile(`^[+-]?\d+$`)
	plainDecPattern   = regexp.MustCompile(`^[+-]?\d+\.\d+$`)
	sciNumberPattern  = regexp.MustCompile(`^[+-]?\d+(?:[.,]\d+)?[eE][+-]?\d+$`)
	dotDatePattern    = regexp.MustCompile(`^(\d{1,2})\.(\d{1,2})\.(\d{4})(?:[ T](\d{1,2}):(\d{2})(?::(\d{2}))?)?$`)
	slashDatePattern  = regexp.MustCompile(`^(\d{1,2})/(\d{1,2})/(\d{4})(?:[ T](\d{1,2}):(\d{2})(?::(\d{2}))?)?$`)
	isoSlashDate      = regexp.MustCompile(`^(\d{4})/(\d{1,2})/(\d{1,2})(?:[ T](\d{1,2}):(\d{2})(?::(\d{2}))?)?$`)
	isoSpaceDateTime  = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})[ T](\d{1,2}):(\d{2})(?::(\d{2}))?$`)
	isoDateOnlyRegexp = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

// detectLocale infers LocaleSettings from explicit user overrides, delimiter,
// and sample cell values.
func detectLocale(rows [][]string, delimiter, localeOverride, dateOrderOverride string) LocaleSettings {
	deScore := 0
	enScore := 0
	dmyHits := 0
	mdyHits := 0
	dotDateHits := 0

	if delimiter == ";" {
		deScore += 3
	}

	limit := min(len(rows), 200)
	for _, row := range rows[:limit] {
		for _, cell := range row {
			s := strings.TrimSpace(cell)
			if s == "" {
				continue
			}
			// Check European dot dates (strong signal for European locale).
			if m := dotDatePattern.FindStringSubmatch(s); m != nil {
				dotDateHits++
				deScore += 2
				continue
			}
			// Check slash dates for disambiguation between DMY and MDY.
			if m := slashDatePattern.FindStringSubmatch(s); m != nil {
				a, _ := strconv.Atoi(m[1])
				b, _ := strconv.Atoi(m[2])
				if a > 12 && b >= 1 && b <= 12 {
					dmyHits += 3
					deScore++
				} else if b > 12 && a >= 1 && a <= 12 {
					mdyHits += 3
					enScore++
				}
				continue
			}
			cleaned, _, _ := stripNumberDecorations(s)
			if cleaned == "" {
				continue
			}
			// Unambiguous European decimal comma with thousands dots or comma decimal.
			if strings.Contains(cleaned, ",") && strings.Contains(cleaned, ".") {
				lastDot := strings.LastIndexByte(cleaned, '.')
				lastComma := strings.LastIndexByte(cleaned, ',')
				if lastComma > lastDot && deStrictPattern.MatchString(cleaned) {
					deScore += 4
				} else if lastDot > lastComma && enStrictPattern.MatchString(cleaned) {
					enScore += 4
				}
			} else if strings.Contains(cleaned, ",") {
				// Single comma: if not 3 digits after comma (e.g. "12,5" or "12,50"), definitely decimal comma.
				if strings.Count(cleaned, ",") == 1 {
					idx := strings.IndexByte(cleaned, ',')
					after := cleaned[idx+1:]
					if isAllDigits(after) && len(after) != 3 {
						deScore += 2
					}
				}
			} else if strings.Contains(cleaned, ".") {
				if strings.Count(cleaned, ".") == 1 {
					idx := strings.IndexByte(cleaned, '.')
					after := cleaned[idx+1:]
					if isAllDigits(after) && len(after) != 3 {
						enScore += 2
					}
				}
			}
		}
	}

	loc := "en"
	if localeOverride == "de" || localeOverride == "en" {
		loc = localeOverride
	} else if deScore > enScore {
		loc = "de"
	}

	decSep := "."
	if loc == "de" {
		decSep = ","
	}

	var dateOrder string
	switch dateOrderOverride {
	case "ymd", "dmy", "mdy":
		dateOrder = dateOrderOverride
	default:
		switch {
		case dmyHits > mdyHits:
			dateOrder = "dmy"
		case mdyHits > dmyHits:
			dateOrder = "mdy"
		case dotDateHits > 0 || loc == "de":
			dateOrder = "dmy"
		default:
			dateOrder = "ymd"
		}
	}

	return LocaleSettings{
		Locale:           loc,
		DecimalSeparator: decSep,
		DateOrder:        dateOrder,
	}
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// stripNumberDecorations trims whitespace, NBSPs, currency symbols, and percent
// signs from a numeric cell string.
func stripNumberDecorations(raw string) (cleaned string, currency string, percent bool) {
	s := strings.TrimSpace(raw)
	// Reject phone-like strings with '+' followed by space or dash.
	if strings.HasPrefix(s, "+") && strings.ContainsAny(s, " -()") {
		return "", "", false
	}
	// Replace non-breaking spaces and narrow no-break spaces with regular space.
	s = strings.ReplaceAll(s, "\u00a0", " ")
	s = strings.ReplaceAll(s, "\u202f", " ")
	s = strings.TrimSpace(s)
	if s == "" {
		return "", "", false
	}

	if strings.HasSuffix(s, "%") {
		percent = true
		s = strings.TrimSpace(strings.TrimSuffix(s, "%"))
	}

	// Leading or trailing currency symbols / ISO codes.
	currencies := []struct {
		token string
		code  string
	}{
		{"€", "EUR"},
		{"EUR", "EUR"},
		{"$", "USD"},
		{"USD", "USD"},
		{"£", "GBP"},
		{"GBP", "GBP"},
		{"¥", "JPY"},
		{"JPY", "JPY"},
		{"CHF", "CHF"},
	}
	for _, c := range currencies {
		if strings.HasPrefix(s, c.token) {
			currency = c.code
			s = strings.TrimSpace(strings.TrimPrefix(s, c.token))
			break
		}
		if strings.HasSuffix(s, c.token) {
			currency = c.code
			s = strings.TrimSpace(strings.TrimSuffix(s, c.token))
			break
		}
	}
	// Handle "-€ 10,50" where sign precedes currency.
	if currency == "" && (strings.HasPrefix(s, "-") || strings.HasPrefix(s, "+")) {
		sign := s[:1]
		rest := strings.TrimSpace(s[1:])
		for _, c := range currencies {
			if strings.HasPrefix(rest, c.token) {
				currency = c.code
				s = sign + strings.TrimSpace(strings.TrimPrefix(rest, c.token))
				break
			}
		}
	}
	// Remove space-grouped thousands like "1 234,56" (only when grouping is valid).
	if strings.Contains(s, " ") {
		parts := strings.Split(s, " ")
		if len(parts) >= 2 {
			valid := true
			for i, p := range parts {
				check := p
				if i == 0 {
					check = strings.TrimLeft(check, "+-")
					if len(check) == 0 || len(check) > 3 || !isAllDigits(check) {
						valid = false
						break
					}
				} else if i < len(parts)-1 {
					if len(check) != 3 || !isAllDigits(check) {
						valid = false
						break
					}
				} else {
					// Last group may carry decimal part.
					intPart := check
					if idx := strings.IndexAny(check, ".,"); idx >= 0 {
						intPart = check[:idx]
					}
					if len(intPart) != 3 || !isAllDigits(intPart) {
						valid = false
						break
					}
				}
			}
			if valid {
				s = strings.Join(parts, "")
			}
		}
	}
	return s, currency, percent
}

// parseLocaleNumber parses a number string according to loc without ever using
// float64. Exact digits are preserved verbatim.
func parseLocaleNumber(raw string, loc LocaleSettings) (ParsedNumber, error) {
	cleaned, currency, percent := stripNumberDecorations(raw)
	if cleaned == "" {
		return ParsedNumber{}, errNotNumber
	}

	// Reject plain dates that happen to have dots.
	if dotDatePattern.MatchString(cleaned) {
		return ParsedNumber{}, errNotNumber
	}

	var canonical string
	switch {
	case plainIntPattern.MatchString(cleaned):
		canonical = strings.TrimPrefix(cleaned, "+")
	case sciNumberPattern.MatchString(cleaned):
		norm := strings.Replace(cleaned, ",", ".", 1)
		norm = strings.TrimPrefix(norm, "+")
		exact, err := exactScientificToDecimal(norm)
		if err != nil {
			return ParsedNumber{}, errNotNumber
		}
		canonical = exact
	case loc.DecimalSeparator == ",":
		switch {
		case deStrictPattern.MatchString(cleaned):
			// Strip thousands dots and turn decimal comma into '.'.
			noThousands := strings.ReplaceAll(cleaned, ".", "")
			canonical = strings.Replace(noThousands, ",", ".", 1)
			canonical = strings.TrimPrefix(canonical, "+")
		case plainDecPattern.MatchString(cleaned):
			// Accept canonical '.' decimals even in DE locale when not 3-digit thousands
			// (e.g. 12.5 or 0.25 or canonical JSON/XLSX numeric text).
			canonical = strings.TrimPrefix(cleaned, "+")
		default:
			return ParsedNumber{}, errNotNumber
		}
	default: // '.' decimal separator
		switch {
		case plainDecPattern.MatchString(cleaned):
			canonical = strings.TrimPrefix(cleaned, "+")
		case enStrictPattern.MatchString(cleaned):
			canonical = strings.ReplaceAll(cleaned, ",", "")
			canonical = strings.TrimPrefix(canonical, "+")
		default:
			return ParsedNumber{}, errNotNumber
		}
	}

	// Verify exact rational form and guard bounds.
	if _, ok := new(big.Rat).SetString(canonical); !ok {
		return ParsedNumber{}, errNotNumber
	}

	unsigned := strings.TrimPrefix(canonical, "-")
	leadingZero := len(unsigned) > 1 && unsigned[0] == '0' && unsigned[1] != '.'
	// Normalize leading zeros in canonical output (e.g. "007" -> "7", "-00.5" -> "-0.5").
	canonical = normalizeCanonicalDecimal(canonical)

	fracLen := 0
	isInt := true
	if idx := strings.IndexByte(canonical, '.'); idx >= 0 {
		fracLen = len(canonical) - idx - 1
		isInt = false
	}

	return ParsedNumber{
		Canonical:    canonical,
		IsInteger:    isInt,
		FractionLen:  fracLen,
		HasCurrency:  currency != "",
		CurrencyCode: currency,
		HasPercent:   percent,
		LeadingZero:  leadingZero,
	}, nil
}

func normalizeCanonicalDecimal(s string) string {
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	intPart, fracPart, hasFrac := strings.Cut(s, ".")
	intPart = strings.TrimLeft(intPart, "0")
	if intPart == "" {
		intPart = "0"
	}
	out := intPart
	if hasFrac {
		out += "." + fracPart
	}
	if neg && strings.Trim(out, "0.") != "" {
		return "-" + out
	}
	return out
}

// exactScientificToDecimal converts scientific notation (e.g. "1.25E+4" or
// "1.5e-3") to an exact plain decimal string using integer/string arithmetic
// (never float64).
func exactScientificToDecimal(s string) (string, error) {
	neg := false
	if strings.HasPrefix(s, "-") {
		neg = true
		s = s[1:]
	}
	idx := strings.IndexAny(s, "eE")
	if idx < 0 {
		return "", errNotNumber
	}
	mantissa := s[:idx]
	exp, err := strconv.Atoi(s[idx+1:])
	if err != nil || exp > 40 || exp < -40 {
		return "", errNotNumber
	}
	intPart, fracPart, _ := strings.Cut(mantissa, ".")
	digits := intPart + fracPart
	if digits == "" || !isAllDigits(digits) {
		return "", errNotNumber
	}
	// Decimal point position from the start of digits.
	pos := len(intPart) + exp
	var out string
	switch {
	case pos <= 0:
		out = "0." + strings.Repeat("0", -pos) + digits
	case pos >= len(digits):
		out = digits + strings.Repeat("0", pos-len(digits))
	default:
		out = digits[:pos] + "." + digits[pos:]
	}
	if strings.Contains(out, ".") {
		out = strings.TrimRight(out, "0")
		out = strings.TrimRight(out, ".")
	}
	out = normalizeCanonicalDecimal(out)
	if neg && strings.Trim(out, "0.") != "" {
		return "-" + out, nil
	}
	return out, nil
}

// parseLocaleDate parses a date-only string into canonical "YYYY-MM-DD".
func parseLocaleDate(raw string, loc LocaleSettings) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errNotDate
	}
	if isoDateOnlyRegexp.MatchString(s) {
		if _, err := time.Parse(time.DateOnly, s); err != nil {
			return "", errNotDate
		}
		return s, nil
	}
	if m := dotDatePattern.FindStringSubmatch(s); m != nil && m[4] == "" {
		return validDate(m[3], m[2], m[1])
	}
	if m := isoSlashDate.FindStringSubmatch(s); m != nil && m[4] == "" {
		return validDate(m[1], m[2], m[3])
	}
	if m := slashDatePattern.FindStringSubmatch(s); m != nil && m[4] == "" {
		return parseSlashDate(m[1], m[2], m[3], loc)
	}
	return "", errNotDate
}

// parseLocaleDateTime parses a date or date-and-time string into canonical
// UTC RFC 3339 (e.g. "2026-12-02T14:30:00Z").
func parseLocaleDateTime(raw string, loc LocaleSettings) (string, bool, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false, errNotDateTime
	}
	// RFC 3339 / ISO with timezone.
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC().Format(time.RFC3339Nano), true, nil
	}
	// ISO date + time without timezone -> interpret as UTC.
	if m := isoSpaceDateTime.FindStringSubmatch(s); m != nil {
		iso, err := validDateTime(m[1], m[2], m[3], m[4], m[5], m[6])
		return iso, true, err
	}
	// European DD.MM.YYYY [HH:MM[:SS]].
	if m := dotDatePattern.FindStringSubmatch(s); m != nil {
		if m[4] == "" {
			d, err := validDate(m[3], m[2], m[1])
			if err != nil {
				return "", false, err
			}
			return d + "T00:00:00Z", false, nil
		}
		iso, err := validDateTime(m[3], m[2], m[1], m[4], m[5], m[6])
		return iso, true, err
	}
	// YYYY/MM/DD [HH:MM[:SS]].
	if m := isoSlashDate.FindStringSubmatch(s); m != nil {
		if m[4] == "" {
			d, err := validDate(m[1], m[2], m[3])
			if err != nil {
				return "", false, err
			}
			return d + "T00:00:00Z", false, nil
		}
		iso, err := validDateTime(m[1], m[2], m[3], m[4], m[5], m[6])
		return iso, true, err
	}
	// Slash DD/MM/YYYY or MM/DD/YYYY [HH:MM[:SS]].
	if m := slashDatePattern.FindStringSubmatch(s); m != nil {
		d, err := parseSlashDate(m[1], m[2], m[3], loc)
		if err != nil {
			return "", false, err
		}
		if m[4] == "" {
			return d + "T00:00:00Z", false, nil
		}
		parts := strings.Split(d, "-")
		iso, err := validDateTime(parts[0], parts[1], parts[2], m[4], m[5], m[6])
		return iso, true, err
	}
	// Pure ISO date -> midnight UTC.
	if d, err := parseLocaleDate(s, loc); err == nil {
		return d + "T00:00:00Z", false, nil
	}
	return "", false, errNotDateTime
}

func parseSlashDate(first, second, year string, loc LocaleSettings) (string, error) {
	a, err1 := strconv.Atoi(first)
	b, err2 := strconv.Atoi(second)
	if err1 != nil || err2 != nil {
		return "", errNotDate
	}
	switch loc.DateOrder {
	case "dmy":
		return validDate(year, second, first)
	case "mdy":
		return validDate(year, first, second)
	default:
		if a > 12 {
			return validDate(year, second, first)
		}
		if b > 12 {
			return validDate(year, first, second)
		}
		if loc.Locale == "de" {
			return validDate(year, second, first)
		}
		return validDate(year, first, second)
	}
}

func validDate(yearStr, monthStr, dayStr string) (string, error) {
	y, err1 := strconv.Atoi(yearStr)
	m, err2 := strconv.Atoi(monthStr)
	d, err3 := strconv.Atoi(dayStr)
	if err1 != nil || err2 != nil || err3 != nil || y < 1000 || y > 9999 || m < 1 || m > 12 || d < 1 || d > 31 {
		return "", errNotDate
	}
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	if t.Year() != y || int(t.Month()) != m || t.Day() != d {
		return "", errNotDate
	}
	return fmt.Sprintf("%04d-%02d-%02d", y, m, d), nil
}

func validDateTime(yearStr, monthStr, dayStr, hourStr, minStr, secStr string) (string, error) {
	d, err := validDate(yearStr, monthStr, dayStr)
	if err != nil {
		return "", errNotDateTime
	}
	h, err1 := strconv.Atoi(hourStr)
	minVal, err2 := strconv.Atoi(minStr)
	sec := 0
	var err3 error
	if secStr != "" {
		sec, err3 = strconv.Atoi(secStr)
	}
	if err1 != nil || err2 != nil || err3 != nil || h < 0 || h > 23 || minVal < 0 || minVal > 59 || sec < 0 || sec > 59 {
		return "", errNotDateTime
	}
	return fmt.Sprintf("%sT%02d:%02d:%02dZ", d, h, minVal, sec), nil
}

// parseBoolean parses boolean cell values across English and German locales.
// If strictWord is true (used during type inference), "1" and "0" are not
// treated as booleans so integer columns aren't misclassified as checkboxes.
func parseBoolean(raw string, strictWord bool) (bool, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "true", "yes", "ja", "wahr", "✓":
		return true, nil
	case "false", "no", "nein", "falsch":
		return false, nil
	}
	if !strictWord {
		switch s {
		case "1", "x":
			return true, nil
		case "0":
			return false, nil
		}
	}
	return false, errNotBoolean
}
