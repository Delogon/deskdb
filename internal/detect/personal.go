package detect

import (
	"net/mail"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// What a personal column looks like or is called. The first five are found by
// content and by name; the others by name only.
const (
	PersonalEmail      = "email"
	PersonalPhone      = "phone"
	PersonalIBAN       = "iban"
	PersonalAddress    = "address"
	PersonalNationalID = "national_id"
	PersonalBirthdate  = "birthdate"
	PersonalName       = "name"
	// PersonalSensitive is a column named like pay, health or religion.
	PersonalSensitive = "sensitive"
	// personalNameAlone is a column called just "Name": personal only when
	// the rest of the table says people (see Personal).
	personalNameAlone = "name_alone"
)

// By says what a personal suggestion rests on.
const (
	ByContent = "content"
	ByName    = "name"
)

const (
	personalSample = 200 // filled values looked at
	personalShare  = 0.7 // share of them that must look alike
)

// PersonalHit is a suggestion to mark one column as personal data.
type PersonalHit struct {
	Kind string `json:"kind"`
	By   string `json:"by" enum:"content,name"`
}

var (
	phonePattern    = regexp.MustCompile(`^[+\d][\d\s().\-/]{5,24}\d$`)
	ssnPattern      = regexp.MustCompile(`^(\d{3})-(\d{2})-(\d{4})$`)
	ninoPattern     = regexp.MustCompile(`^[A-CEGHJ-PR-TW-Z][A-CEGHJ-NPR-TW-Z]\s?\d{2}\s?\d{2}\s?\d{2}\s?[A-D]$`)
	ahvPattern      = regexp.MustCompile(`^756\.\d{4}\.\d{4}\.\d{2}$`)
	steuerIDPattern = regexp.MustCompile(`^[1-9]\d{10}$`)
	// A postal code and a town: 10115 Berlin, 1011 AB Amsterdam, SW1A 1AA.
	postalTownPattern = regexp.MustCompile(`^(\d{5}|\d{4}\s?[A-Z]{2})\s+\p{L}[\p{L}.\-' ]{1,40}$`)
	datePattern       = regexp.MustCompile(`^(\d{4}[-/.]\d{1,2}[-/.]\d{1,2}|\d{1,2}[-/.]\d{1,2}[-/.]\d{2,4})$`)
	ukPostcodePattern = regexp.MustCompile(`^[A-Z]{1,2}\d[A-Z\d]?\s?\d[A-Z]{2}$`)
	// A street and a house number, in either order.
	streetFirstPattern  = regexp.MustCompile(`^\p{Lu}[\p{L}.\-' ]{2,40}\s\d{1,4}\s?[a-zA-Z]?(\s?[-/]\s?\d{1,4})?$`)
	streetLastPattern   = regexp.MustCompile(`^\d{1,4}[a-zA-Z]?\s\p{Lu}[\p{L}.\-' ]{2,40}$`)
	streetWordSuffixes  = []string{"straße", "strasse", "str.", "weg", "allee", "platz", "gasse", "ring", "damm", "ufer", "chaussee", "street", "road", "avenue", "lane", "drive", "boulevard", "way", "st.", "rd.", "ave."}
	streetWordInfixOnly = []string{" street", " road", " avenue", " lane", " drive", " boulevard", " way"}
)

// PersonalByContent says what the filled values among the first 200 look
// like when at least 70 % of them look alike: an e-mail address, an IBAN, a
// national id, a phone number or a postal address. It returns "" when they
// look like nothing in particular.
func PersonalByContent(values []string) string {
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
		case IsEmail(v):
			counts[PersonalEmail]++
		case IsIBAN(v):
			counts[PersonalIBAN]++
		case IsNationalID(v):
			counts[PersonalNationalID]++
		case IsPhone(v) && phoneHint(v):
			counts[PersonalPhone]++
		case IsPostalAddress(v):
			counts[PersonalAddress]++
		}
	}
	if filled == 0 {
		return ""
	}
	for _, kind := range []string{PersonalEmail, PersonalIBAN, PersonalNationalID, PersonalPhone, PersonalAddress} {
		if float64(counts[kind]) >= personalShare*float64(filled) {
			return kind
		}
	}
	return ""
}

// phoneHint is true for a number written like a phone number: with a plus,
// brackets, spaces or dashes, or a leading zero. A bare run of digits is as
// likely an order number.
func phoneHint(s string) bool {
	return strings.HasPrefix(s, "+") || strings.ContainsAny(s, "()- /.") || (strings.HasPrefix(s, "0") && len(s) >= 9)
}

// IsEmail checks the shape of an e-mail address.
func IsEmail(s string) bool {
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

// IsPhone checks the shape of a phone number: 7 to 15 digits, and not a date.
func IsPhone(s string) bool {
	if !phonePattern.MatchString(s) || datePattern.MatchString(s) {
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

// IsIBAN checks the shape of an IBAN, spaces allowed, and its check digits
// (ISO 13616, modulo 97).
func IsIBAN(s string) bool {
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

// IsNationalID checks the shape of a national identity number that has a
// fixed form: a US social security number, a UK national insurance number, a
// Swiss AHV number (with its check digit) and a German tax id (with its check
// digit).
func IsNationalID(s string) bool {
	switch {
	case ssnPattern.MatchString(s):
		m := ssnPattern.FindStringSubmatch(s)
		return m[1] != "000" && m[1] != "666" && m[1][0] != '9' && m[2] != "00" && m[3] != "0000"
	case ninoPattern.MatchString(strings.ToUpper(s)):
		up := strings.ToUpper(s)
		return !strings.HasPrefix(up, "BG") && !strings.HasPrefix(up, "GB") && !strings.HasPrefix(up, "NK") &&
			!strings.HasPrefix(up, "KN") && !strings.HasPrefix(up, "TN") && !strings.HasPrefix(up, "NT") && !strings.HasPrefix(up, "ZZ")
	case ahvPattern.MatchString(s):
		return ean13Valid(strings.ReplaceAll(s, ".", ""))
	case steuerIDPattern.MatchString(s):
		return steuerIDValid(s)
	}
	return false
}

func ean13Valid(d string) bool {
	if len(d) != 13 {
		return false
	}
	sum := 0
	for i := 0; i < 12; i++ {
		n := int(d[i] - '0')
		if i%2 == 1 {
			n *= 3
		}
		sum += n
	}
	return (10-sum%10)%10 == int(d[12]-'0')
}

// steuerIDValid checks the check digit of a German tax id (ISO 7064, modulo
// 11,10).
func steuerIDValid(d string) bool {
	product := 10
	for i := 0; i < 10; i++ {
		sum := (int(d[i]-'0') + product) % 10
		if sum == 0 {
			sum = 10
		}
		product = (sum * 2) % 11
	}
	check := 11 - product
	if check == 10 {
		check = 0
	}
	return check == int(d[10]-'0')
}

// IsPostalAddress checks for a postal code with a town, or a street with a
// house number. Both are shapes of the addresses people write; a street is
// only taken as one when it has a street word in it, so that "Room 12" is
// not an address.
func IsPostalAddress(s string) bool {
	if utf8.RuneCountInString(s) > 60 {
		return false
	}
	if postalTownPattern.MatchString(s) || ukPostcodePattern.MatchString(strings.ToUpper(s)) {
		return true
	}
	if !streetFirstPattern.MatchString(s) && !streetLastPattern.MatchString(s) {
		return false
	}
	low := strings.ToLower(s)
	for _, suffix := range streetWordSuffixes {
		if strings.Contains(low, suffix) {
			return true
		}
	}
	for _, infix := range streetWordInfixOnly {
		if strings.Contains(low, infix) {
			return true
		}
	}
	return false
}

// personalWords are single words of a column name that point to personal
// data, in English and German, lower case.
var personalWords = map[string]string{
	"email": PersonalEmail, "mail": PersonalEmail, "emailadresse": PersonalEmail,
	"phone": PersonalPhone, "telephone": PersonalPhone, "mobile": PersonalPhone, "fax": PersonalPhone,
	"telefon": PersonalPhone, "telefonnummer": PersonalPhone, "handy": PersonalPhone, "handynummer": PersonalPhone,
	"mobil": PersonalPhone, "mobilnummer": PersonalPhone, "tel": PersonalPhone, "rufnummer": PersonalPhone,
	"iban": PersonalIBAN, "kontonummer": PersonalIBAN,
	"address": PersonalAddress, "adresse": PersonalAddress, "anschrift": PersonalAddress, "street": PersonalAddress,
	"strasse": PersonalAddress, "straße": PersonalAddress, "str": PersonalAddress, "zip": PersonalAddress,
	"zipcode": PersonalAddress, "postcode": PersonalAddress, "postal": PersonalAddress, "plz": PersonalAddress,
	"postleitzahl": PersonalAddress, "hausnummer": PersonalAddress,
	"dob": PersonalBirthdate, "birthday": PersonalBirthdate, "birthdate": PersonalBirthdate, "geburtstag": PersonalBirthdate,
	"geburtsdatum": PersonalBirthdate, "geburtsjahr": PersonalBirthdate, "geboren": PersonalBirthdate, "geb": PersonalBirthdate,
	"ssn": PersonalNationalID, "nino": PersonalNationalID, "steuernummer": PersonalNationalID, "steuerid": PersonalNationalID,
	"sozialversicherungsnummer": PersonalNationalID, "svnr": PersonalNationalID, "personalausweis": PersonalNationalID,
	"ausweisnummer": PersonalNationalID, "passport": PersonalNationalID, "reisepass": PersonalNationalID, "passnummer": PersonalNationalID,
	"firstname": PersonalName, "lastname": PersonalName, "surname": PersonalName, "fullname": PersonalName, "forename": PersonalName,
	"vorname": PersonalName, "nachname": PersonalName, "familienname": PersonalName, "zuname": PersonalName,
	"salary": PersonalSensitive, "wage": PersonalSensitive, "income": PersonalSensitive, "gehalt": PersonalSensitive,
	"lohn": PersonalSensitive, "einkommen": PersonalSensitive, "diagnosis": PersonalSensitive, "medical": PersonalSensitive,
	"health": PersonalSensitive, "religion": PersonalSensitive, "ethnicity": PersonalSensitive, "nationality": PersonalSensitive,
	"diagnose": PersonalSensitive, "krankheit": PersonalSensitive, "gesundheit": PersonalSensitive, "konfession": PersonalSensitive,
	"religionszugehörigkeit": PersonalSensitive, "staatsangehörigkeit": PersonalSensitive,
}

// personalPairs are two-word names.
var personalPairs = map[string]string{
	"e mail": PersonalEmail, "phone number": PersonalPhone, "account number": PersonalIBAN, "zip code": PersonalAddress,
	"post code": PersonalAddress, "house number": PersonalAddress, "date of birth": PersonalBirthdate, "birth date": PersonalBirthdate,
	"geburts datum": PersonalBirthdate, "geb datum": PersonalBirthdate, "social security": PersonalNationalID, "tax id": PersonalNationalID,
	"national id": PersonalNationalID, "steuer id": PersonalNationalID, "first name": PersonalName, "last name": PersonalName,
	"full name": PersonalName, "family name": PersonalName, "telefon nummer": PersonalPhone, "id card": PersonalNationalID,
}

// PersonalByName says what a column's name points to: one of the Personal
// constants, or "" when it points to nothing. A column called only "Name" is
// reported as personalNameAlone; Personal decides about it.
func PersonalByName(name string) string {
	words := splitWords(name)
	if len(words) == 0 {
		return ""
	}
	if len(words) == 1 && words[0] == "name" {
		return personalNameAlone
	}
	for i, w := range words {
		if i+2 < len(words) {
			if kind, ok := personalPairs[w+" "+words[i+1]+" "+words[i+2]]; ok {
				return kind
			}
		}
		if i+1 < len(words) {
			if kind, ok := personalPairs[w+" "+words[i+1]]; ok {
				return kind
			}
			if kind, ok := personalWords[w+words[i+1]]; ok {
				return kind
			}
		}
		if kind, ok := personalWords[w]; ok {
			return kind
		}
	}
	return ""
}

// IsNameAlone reports a name hit that is not yet a suggestion.
func IsNameAlone(kind string) bool { return kind == personalNameAlone }

// splitWords cuts a name into lower case words at anything that is not a
// letter or digit and at a change from lower to upper case: "firstName" and
// "first_name" both give first, name.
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
	return words
}

// PersonalColumn is a column to be judged: its name and its filled values
// (the caller may hand over a sample).
type PersonalColumn struct {
	Name   string
	Values []string
}

// Personal suggests marking a column as personal data. The content decides
// first, whatever the column is called; a name decides when the content says
// nothing. A column called only "Name" counts when another column of the same
// table (others) is personal by content or name, because a bare "Name" is as
// often a product as a person.
func Personal(c PersonalColumn, othersPersonal bool) (PersonalHit, bool) {
	if kind := PersonalByContent(c.Values); kind != "" {
		return PersonalHit{Kind: kind, By: ByContent}, true
	}
	switch kind := PersonalByName(c.Name); kind {
	case "":
		return PersonalHit{}, false
	case personalNameAlone:
		if othersPersonal {
			return PersonalHit{Kind: PersonalName, By: ByName}, true
		}
		return PersonalHit{}, false
	default:
		return PersonalHit{Kind: kind, By: ByName}, true
	}
}

// PersonalColumns judges every column of a table at once. The result is in
// the order of the columns, a zero Kind for a column that is no suggestion.
func PersonalColumns(cols []PersonalColumn) []PersonalHit {
	out := make([]PersonalHit, len(cols))
	strong := make([]bool, len(cols))
	for i, c := range cols {
		if hit, ok := Personal(c, false); ok {
			out[i], strong[i] = hit, true
		}
	}
	for i, c := range cols {
		if strong[i] || PersonalByName(c.Name) != personalNameAlone {
			continue
		}
		for j := range cols {
			if j != i && strong[j] && out[j].Kind != PersonalSensitive {
				out[i] = PersonalHit{Kind: PersonalName, By: ByName}
				break
			}
		}
	}
	return out
}
