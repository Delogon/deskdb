package admin

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/settings"
)

// SecurityTxtPath is where RFC 9116 says to publish the security contact.
const SecurityTxtPath = "/.well-known/security.txt"

// securityTxtValidity is how far ahead the Expires field reaches. The file is
// made for each request from the settings, so it never goes stale; RFC 9116
// asks for less than a year.
const securityTxtValidity = 180 * 24 * time.Hour

// registerSecurityTxt serves /.well-known/security.txt (M5-S11). The file
// exists only while an admin has set a security contact: before that the path
// is 404, so an instance publishes nothing it did not choose to.
func (s *Service) registerSecurityTxt(srv *httpx.Server) {
	srv.Handle("GET "+SecurityTxtPath, http.HandlerFunc(s.securityTxt))
}

func (s *Service) securityTxt(w http.ResponseWriter, r *http.Request) {
	contact, err := s.settings.String(r.Context(), settings.KeySecurityContact)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "Internal Server Error", "The server could not process the request.")
		return
	}
	if contact == "" {
		httpx.WriteProblem(w, r, http.StatusNotFound, "Not Found", "page not found")
		return
	}
	languages, err := s.settings.Strings(r.Context(), settings.KeySecurityLanguages)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "Internal Server Error", "The server could not process the request.")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = fmt.Fprint(w, SecurityTxt(contact, languages, time.Now()))
}

// SecurityTxt renders the file for a contact URI and the languages it reads.
func SecurityTxt(contact string, languages []string, now time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Contact: %s\n", contact)
	expires := now.UTC().Truncate(24 * time.Hour).Add(securityTxtValidity)
	fmt.Fprintf(&b, "Expires: %s\n", expires.Format("2006-01-02T15:04:05.000Z"))
	if len(languages) > 0 {
		fmt.Fprintf(&b, "Preferred-Languages: %s\n", strings.Join(languages, ", "))
	}
	return b.String()
}
