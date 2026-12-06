package tables

import (
	"strings"
	"unicode"

	"github.com/Delogon/deskdb/internal/fieldtypes"
)

// Suggesting the flag (M6-A19). When a field is created or imported DeskDB
// suggests marking it as personal data, by its type (an e-mail address, a
// phone number) and by its name. A suggestion is only shown: the field is
// never flagged without someone saying so.

// What the suggestion rests on.
const (
	SuggestByType = "type"
	SuggestByName = "name"
)

// personalTypes are the field types that hold personal data by nature.
var personalTypes = map[fieldtypes.ID]bool{fieldtypes.Email: true, fieldtypes.Phone: true}

// personalWords are words of a field name that point to personal data, in
// English and German, lower case. A word may be a part of a longer one when
// it is listed in personalStems (iban in "iban_konto"). Words that are too
// common alone to mean much are in personalOnlyAlone and count only when
// they are the whole name.
var personalWords = map[string]bool{
	// English
	"firstname": true, "lastname": true, "surname": true, "fullname": true, "forename": true,
	"address": true, "street": true, "zip": true, "zipcode": true, "postcode": true, "postal": true,
	"birthday": true, "birthdate": true, "birth": true, "dob": true, "born": true,
	"iban": true, "bic": true, "salary": true, "wage": true, "income": true, "ssn": true,
	"passport": true, "diagnosis": true, "medical": true, "health": true, "religion": true,
	"ethnicity": true, "nationality": true, "email": true, "phone": true, "mobile": true, "telephone": true,
	// German
	"vorname": true, "nachname": true, "familienname": true, "zuname": true, "anschrift": true,
	"adresse": true, "strasse": true, "straße": true, "plz": true, "postleitzahl": true,
	"geburtstag": true, "geburtsdatum": true, "geburt": true, "gehalt": true, "lohn": true,
	"einkommen": true, "steuernummer": true, "personalausweis": true, "reisepass": true,
	"diagnose": true, "krankheit": true, "gesundheit": true, "konfession": true, "religionszugehörigkeit": true,
	"staatsangehörigkeit": true, "telefon": true, "handy": true, "mobil": true, "mail": true,
}

// personalPairs are two-word names that point to personal data.
var personalPairs = map[string]bool{
	"first name": true, "last name": true, "full name": true, "family name": true, "date of birth": true,
	"birth date": true, "tax id": true, "social security": true, "account number": true, "phone number": true,
	"zip code": true, "post code": true, "e mail": true, "steuer id": true, "kontonummer": true,
	"geburts datum": true, "telefon nummer": true,
}

// personalOnlyAlone are words that suggest the flag only as the whole name:
// "Name" is probably a person, "Product name" is not.
var personalOnlyAlone = map[string]bool{"name": true}

// PersonalSuggestion says why a field that is not marked looks like personal
// data: SuggestByType, SuggestByName, or "" when nothing points to it.
func PersonalSuggestion(name string, typ fieldtypes.ID) string {
	if personalTypes[typ] {
		return SuggestByType
	}
	words := splitWords(name)
	if len(words) == 0 {
		return ""
	}
	if len(words) == 1 && personalOnlyAlone[words[0]] {
		return SuggestByName
	}
	for i, w := range words {
		if personalWords[w] {
			return SuggestByName
		}
		if i+1 < len(words) && personalPairs[w+" "+words[i+1]] {
			return SuggestByName
		}
	}
	return ""
}

// splitWords cuts a field name into lower case words at anything that is not
// a letter or digit, and at a change from lower to upper case, so that
// "firstName" and "first_name" both give first, name.
func splitWords(name string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	var prev rune
	for _, r := range name {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
		case unicode.IsUpper(r) && unicode.IsLower(prev):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
		prev = r
	}
	flush()
	// Join "first name" split as two words into the single words the list has.
	out := make([]string, 0, len(words))
	for i := 0; i < len(words); i++ {
		if i+1 < len(words) {
			joined := words[i] + words[i+1]
			if personalWords[joined] {
				out = append(out, joined)
				i++
				continue
			}
		}
		out = append(out, words[i])
	}
	return out
}
