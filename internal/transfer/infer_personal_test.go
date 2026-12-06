package transfer

import "testing"

func TestPersonalByContent(t *testing.T) {
	cases := []struct {
		name   string
		values []string
		want   string
	}{
		{"e-mail", []string{"ada@example.org", "bob@example.com", "", "cy@example.net"}, LooksLikeEmail},
		{"mostly e-mail", []string{"a@x.org", "b@x.org", "c@x.org", "d@x.org", "none"}, LooksLikeEmail},
		{"phone", []string{"+49 30 1234567", "030 7654321", "+1 (555) 010-9999"}, LooksLikePhone},
		{"iban", []string{"DE89 3704 0044 0532 0130 00", "GB82WEST12345698765432"}, LooksLikeIBAN},
		{"a wrong check digit is no iban", []string{"DE89 3704 0044 0532 0130 01"}, ""},
		{"text", []string{"Ada", "Bob", "Cy"}, ""},
		{"a few e-mails in notes", []string{"call ada@example.org", "see below", "x", "y"}, ""},
		{"numbers", []string{"1", "22", "333"}, ""},
		{"empty", []string{"", " "}, ""},
		{"none", nil, ""},
	}
	for _, c := range cases {
		if got := personalByContent(c.values); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
