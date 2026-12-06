package transfer

import (
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

var phoneInferPattern = regexp.MustCompile(`^[+\d][\d\s().\-/]{5,24}\d$`)

var selectPalette = []string{
	"#3b82f6", "#10b981", "#f59e0b", "#ef4444", "#8b5cf6", "#ec4899", "#06b6d4", "#84cc16",
}

// inferColumn inspects up to 200 non-empty sample values for one source column
// and recommends a DeskDB field type and options.
func inferColumn(values []string, loc LocaleSettings) (fieldtypes.ID, map[string]any) {
	samples := make([]string, 0, min(len(values), 200))
	for _, v := range values {
		trimmed := strings.TrimSpace(v)
		if trimmed != "" {
			samples = append(samples, trimmed)
			if len(samples) >= 200 {
				break
			}
		}
	}
	if len(samples) == 0 {
		return fieldtypes.Text, nil
	}

	// 1. Explicit boolean words -> checkbox.
	allBool := true
	for _, s := range samples {
		if _, err := parseBoolean(s, true); err != nil {
			allBool = false
			break
		}
	}
	if allBool {
		return fieldtypes.Checkbox, nil
	}

	// 2. Date-only -> date.
	allDate := true
	for _, s := range samples {
		if _, err := parseLocaleDate(s, loc); err != nil {
			allDate = false
			break
		}
	}
	if allDate {
		return fieldtypes.Date, nil
	}

	// 3. Date or DateTime (with at least one time component) -> dateTime.
	allDateTime := true
	anyTime := false
	for _, s := range samples {
		_, hasTime, err := parseLocaleDateTime(s, loc)
		if err != nil {
			allDateTime = false
			break
		}
		if hasTime {
			anyTime = true
		}
	}
	if allDateTime && anyTime {
		return fieldtypes.DateTime, nil
	}

	// 4. Number (integer, decimal, percent, currency).
	allNum := true
	anyFrac := false
	anyBigInt := false
	anyCurrency := ""
	anyPercent := false
	maxFrac := 0
	for _, s := range samples {
		parsed, err := parseLocaleNumber(s, loc)
		if err != nil || parsed.LeadingZero {
			allNum = false
			break
		}
		if !parsed.IsInteger {
			anyFrac = true
			if parsed.FractionLen > maxFrac {
				maxFrac = parsed.FractionLen
			}
		} else if _, err := strconv.ParseInt(parsed.Canonical, 10, 64); err != nil {
			anyBigInt = true
		}
		if parsed.HasCurrency && anyCurrency == "" {
			anyCurrency = parsed.CurrencyCode
		}
		if parsed.HasPercent {
			anyPercent = true
		}
	}
	if allNum {
		prec := maxFrac
		if prec < 2 {
			prec = 2
		}
		if prec > 10 {
			prec = 10
		}
		switch {
		case anyCurrency != "":
			return fieldtypes.Number, map[string]any{
				"format":    fieldtypes.FormatCurrency,
				"precision": prec,
				"currency":  anyCurrency,
			}
		case anyPercent:
			return fieldtypes.Number, map[string]any{
				"format":    fieldtypes.FormatPercent,
				"precision": prec,
			}
		case anyFrac || anyBigInt:
			return fieldtypes.Number, map[string]any{
				"format":    fieldtypes.FormatDecimal,
				"precision": prec,
			}
		default:
			return fieldtypes.Number, map[string]any{
				"format": fieldtypes.FormatInteger,
			}
		}
	}

	// 5. Email.
	allEmail := true
	for _, s := range samples {
		if !looksLikeEmail(s) {
			allEmail = false
			break
		}
	}
	if allEmail {
		return fieldtypes.Email, nil
	}

	// 6. URL.
	allURL := true
	for _, s := range samples {
		if !looksLikeURL(s) {
			allURL = false
			break
		}
	}
	if allURL {
		return fieldtypes.URL, nil
	}

	// 7. Phone (require '+' or phone punctuation so bare codes don't match).
	allPhone := true
	anyPhoneHint := false
	for _, s := range samples {
		if !looksLikePhone(s) {
			allPhone = false
			break
		}
		if strings.HasPrefix(s, "+") || strings.ContainsAny(s, "()- ") {
			anyPhoneHint = true
		}
	}
	if allPhone && anyPhoneHint {
		return fieldtypes.Phone, nil
	}

	// 8. Long text (multiline or > 120 runes).
	for _, s := range samples {
		if strings.ContainsAny(s, "\r\n") || utf8.RuneCountInString(s) > 120 {
			return fieldtypes.LongText, nil
		}
	}

	// 9. Categorical singleSelect when repeated short labels appear across rows.
	if len(samples) >= 4 {
		distinct := make([]string, 0, 12)
		seen := make(map[string]bool)
		shortEnough := true
		for _, s := range samples {
			if utf8.RuneCountInString(s) > 40 {
				shortEnough = false
				break
			}
			key := strings.ToLower(s)
			if !seen[key] {
				seen[key] = true
				distinct = append(distinct, s)
				if len(distinct) > 12 {
					break
				}
			}
		}
		if shortEnough && len(distinct) >= 2 && len(distinct) <= 12 && len(distinct)*2 <= len(samples) {
			opts := make([]map[string]any, len(distinct))
			for i, name := range distinct {
				opts[i] = map[string]any{
					"name":  name,
					"color": selectPalette[i%len(selectPalette)],
				}
			}
			return fieldtypes.SingleSelect, map[string]any{"options": opts}
		}
	}

	return fieldtypes.Text, nil
}

func looksLikeEmail(s string) bool {
	if strings.ContainsAny(s, " \t\r\n") || !strings.Contains(s, "@") {
		return false
	}
	addr, err := mail.ParseAddress(s)
	if err != nil || addr.Address != s {
		return false
	}
	_, domain, ok := strings.Cut(s, "@")
	return ok && strings.Contains(domain, ".") && !strings.HasPrefix(domain, ".") && !strings.HasSuffix(domain, ".")
}

func looksLikeURL(s string) bool {
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
		return false
	}
	u, err := url.ParseRequestURI(s)
	return err == nil && u.Host != ""
}

func looksLikePhone(s string) bool {
	if !phoneInferPattern.MatchString(s) {
		return false
	}
	digits := 0
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			digits++
		}
	}
	return digits >= 7 && digits <= 15
}

// buildPreviewColumns produces the suggested mapping for every source column.
func buildPreviewColumns(src ParsedSource, t tables.Table, isWritable func(tables.Field) bool) []api.ImportPreviewColumn {
	byLowerName := make(map[string]tables.Field, len(t.Fields))
	for _, f := range t.Fields {
		if !isWritable(f) {
			continue
		}
		byLowerName[strings.ToLower(strings.TrimSpace(f.Name))] = f
	}

	usedFields := make(map[uuid.UUID]bool)
	cols := make([]api.ImportPreviewColumn, len(src.Headers))
	for i, header := range src.Headers {
		colVals := make([]string, 0, min(len(src.Rows), 200))
		samples := make([]string, 0, 5)
		for _, row := range src.Rows {
			if i >= len(row) {
				continue
			}
			v := row[i]
			colVals = append(colVals, v)
			if len(samples) < 5 && strings.TrimSpace(v) != "" {
				samples = append(samples, v)
			}
		}
		inferredType, inferredOpts := inferColumn(colVals, src.Locale)

		action := "create"
		var suggestedID *uuid.UUID
		if f, ok := byLowerName[strings.ToLower(strings.TrimSpace(header))]; ok && !usedFields[f.ID] {
			usedFields[f.ID] = true
			action = "map"
			id := f.ID
			suggestedID = &id
		}

		cols[i] = api.ImportPreviewColumn{
			Index:           i,
			Header:          header,
			InferredType:    string(inferredType),
			InferredOptions: inferredOpts,
			SuggestedAction: action,
			SuggestedField:  suggestedID,
			SampleValues:    samples,
		}
		cols[i].SuggestedPersonal = personalByContent(colVals)
	}
	return cols
}

// Suggesting the personal data flag by content (M6-A20): a sample of a
// column is checked for e-mail addresses, phone numbers and IBANs, whatever
// the column is called. The import preview proposes the flag; it is only a
// proposal.
const (
	personalSample    = 200 // values looked at
	personalShare     = 0.7 // share of them that must look alike
	personalMinValues = 1
)

// What a column looks like.
const (
	LooksLikeEmail = "email"
	LooksLikePhone = "phone"
	LooksLikeIBAN  = "iban"
)

// personalByContent says what the values of a column look like when most of
// the filled ones among the first personalSample are e-mail addresses, phone
// numbers or IBANs, and "" otherwise.
func personalByContent(values []string) string {
	counts := map[string]int{}
	filled := 0
	for _, raw := range values {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if filled++; filled > personalSample {
			filled = personalSample
			break
		}
		switch {
		case looksLikeEmail(v):
			counts[LooksLikeEmail]++
		case looksLikeIBAN(v):
			counts[LooksLikeIBAN]++
		case looksLikePhone(v):
			counts[LooksLikePhone]++
		}
	}
	if filled < personalMinValues {
		return ""
	}
	for _, kind := range []string{LooksLikeEmail, LooksLikeIBAN, LooksLikePhone} {
		if float64(counts[kind]) >= personalShare*float64(filled) {
			return kind
		}
	}
	return ""
}

// looksLikeIBAN checks the shape of an IBAN, spaces allowed, and its check
// digits (ISO 13616, modulo 97).
func looksLikeIBAN(s string) bool {
	s = strings.ToUpper(strings.ReplaceAll(s, " ", ""))
	if len(s) < 15 || len(s) > 34 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		letter, digit := c >= 'A' && c <= 'Z', c >= '0' && c <= '9'
		switch {
		case i < 2 && !letter, i >= 2 && i < 4 && !digit, !letter && !digit:
			return false
		}
	}
	rest := 0
	for _, c := range s[4:] + s[:4] {
		switch {
		case c >= '0' && c <= '9':
			rest = (rest*10 + int(c-'0')) % 97
		default:
			rest = (rest*100 + int(c-'A') + 10) % 97
		}
	}
	return rest == 1
}
