package views

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPublicPageSpeaksTheRequestedLanguage(t *testing.T) {
	for _, tc := range []struct {
		header, lang, wantAsk, wantButton string
	}{
		{"", "en", "Enter the password to view this link.", "View"},
		{"fr-FR,en;q=0.5", "en", "Enter the password to view this link.", "View"},
		{"de-DE,de;q=0.9,en;q=0.8", "de", "Geben Sie das Passwort ein, um diesen Link anzusehen.", "Ansehen"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/s/x", nil)
		if tc.header != "" {
			req.Header.Set("Accept-Language", tc.header)
		}
		lang, text := publicLanguage(req)
		var page strings.Builder
		if err := publicTemplate.Execute(&page, publicPage{Lang: lang, T: text, Name: "Shared", Challenge: true, Wrong: true}); err != nil {
			t.Fatal(err)
		}
		html := page.String()
		if lang != tc.lang || !strings.Contains(html, `<html lang="`+tc.lang+`">`) ||
			!strings.Contains(html, tc.wantAsk) || !strings.Contains(html, "<button>"+tc.wantButton+"</button>") ||
			!strings.Contains(html, text.WrongPassword) {
			t.Errorf("%q: lang %q, page %s", tc.header, lang, html)
		}
	}
}
