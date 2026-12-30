package transfer

// M8-P18: the import's way of reading a cell, for the field type suggestions
// and for the conversion that accepting one starts.

import (
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/detect"
)

// FieldTypeReader is detect.FieldTypeReader with the import's parsers.
type FieldTypeReader struct{}

var _ detect.FieldTypeReader = FieldTypeReader{}

// Number reads a number with the given decimal separator.
func (FieldTypeReader) Number(s, decimal string) (detect.FieldTypeNumber, bool) {
	p, err := parseLocaleNumber(s, LocaleSettings{DecimalSeparator: decimal})
	if err != nil {
		return detect.FieldTypeNumber{}, false
	}
	return detect.FieldTypeNumber{
		Canonical: p.Canonical, Fraction: p.FractionLen, Currency: p.CurrencyCode,
		Percent: p.HasPercent, LeadingZero: p.LeadingZero,
	}, true
}

// ambiguousWithout reports a date the import would have to guess about.
func ambiguousWithout(s, order string) bool {
	return order == "" && slashDatePattern.MatchString(strings.TrimSpace(s))
}

// Date reads a day.
func (FieldTypeReader) Date(s, order string) (string, bool) {
	if ambiguousWithout(s, order) {
		return "", false
	}
	d, err := parseLocaleDate(s, LocaleSettings{DateOrder: order})
	return d, err == nil
}

// DateTime reads a moment; a value without a zone is a wall clock in zone.
func (FieldTypeReader) DateTime(s, order, zone string) (string, bool, bool) {
	if ambiguousWithout(s, order) {
		return "", false, false
	}
	iso, hasTime, err := parseLocaleDateTime(s, LocaleSettings{DateOrder: order})
	if err != nil {
		return "", false, false
	}
	if _, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(s)); err == nil {
		return iso, true, true
	}
	wall, err := time.Parse(time.RFC3339Nano, iso)
	if err != nil {
		return "", false, false
	}
	if zone != "" && zone != "UTC" {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			return "", false, false
		}
		wall = time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), 0, loc)
	}
	return wall.UTC().Format(time.RFC3339Nano), hasTime, true
}

// Bool reads a yes or no, including "x" and 1 or 0.
func (FieldTypeReader) Bool(s string) (bool, bool) {
	v, err := parseBoolean(s, false)
	return v, err == nil
}

// URL reports a web address.
func (FieldTypeReader) URL(s string) bool { return looksLikeURL(s) }
