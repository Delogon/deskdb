package transfer

import (
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/detect"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

// personalSampleSize is how many filled values of a column the personal data
// detection looks at.
const personalSampleSize = 200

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

func looksLikeEmail(s string) bool { return detect.IsEmail(s) }

func looksLikeURL(s string) bool {
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
		return false
	}
	u, err := url.ParseRequestURI(s)
	return err == nil && u.Host != ""
}

func looksLikePhone(s string) bool { return detect.IsPhone(s) }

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
	}
	personal := make([]detect.PersonalColumn, len(src.Headers))
	for i, header := range src.Headers {
		vals := make([]string, 0, personalSampleSize)
		for _, row := range src.Rows {
			if i < len(row) && strings.TrimSpace(row[i]) != "" {
				vals = append(vals, row[i])
				if len(vals) >= personalSampleSize {
					break
				}
			}
		}
		personal[i] = detect.PersonalColumn{Name: header, Values: vals}
	}
	for i, hit := range detect.PersonalColumns(personal) {
		cols[i].SuggestedPersonal, cols[i].SuggestedPersonalBy = hit.Kind, hit.By
	}
	return cols
}

// What a column looks like (M6-A20, extended by M7-D17 in internal/detect).
const (
	LooksLikeEmail = detect.PersonalEmail
	LooksLikePhone = detect.PersonalPhone
	LooksLikeIBAN  = detect.PersonalIBAN
)

// personalByContent says what the values of a column look like when most of
// the filled ones are personal data by shape; "" otherwise.
func personalByContent(values []string) string { return detect.PersonalByContent(values) }

func looksLikeIBAN(s string) bool { return detect.IsIBAN(s) }
