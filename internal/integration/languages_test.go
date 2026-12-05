package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/mail"
)

// Languages (#90): the stored language of a person, and the server texts that
// follow the request's Accept-Language.

func language(code string) http.Header {
	return http.Header{
		"Origin":          {"http://localhost"},
		"Sec-Fetch-Site":  {"same-origin"},
		"Accept-Language": {code},
	}
}

func TestLanguageIsStoredPerUserAndUsedForMail(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()
	ctx := context.Background()

	// No choice yet: the session says so, and mail goes out in English.
	if got := ada.session().User.Locale; got != "" {
		t.Fatalf("locale before a choice = %q, want empty", got)
	}
	if got := mail.UserLang(ctx, s.pool, adminEmail); got != "en" {
		t.Fatalf("mail language before a choice = %q, want en", got)
	}

	ada.send(http.MethodPut, apiPrefix+"/auth/locale", map[string]string{"locale": "de"}).wantStatus(http.StatusNoContent)
	if got := ada.session().User.Locale; got != "de" {
		t.Fatalf("locale after the choice = %q, want de", got)
	}
	if got := mail.UserLang(ctx, s.pool, strings.ToUpper(adminEmail)); got != "de" {
		t.Fatalf("mail language = %q, want de (the address is matched without regard to case)", got)
	}
	if got := mail.UserLangByID(ctx, s.pool, uuid.Nil); got != "en" {
		t.Fatalf("mail language of an unknown account = %q, want en", got)
	}

	// A region keeps its language; anything else is refused.
	ada.send(http.MethodPut, apiPrefix+"/auth/locale", map[string]string{"locale": "de-AT"}).wantStatus(http.StatusNoContent)
	if got := mail.UserLang(ctx, s.pool, adminEmail); got != "de" {
		t.Fatalf("mail language for de-AT = %q, want de", got)
	}
	ada.send(http.MethodPut, apiPrefix+"/auth/locale", map[string]string{"locale": "Deutsch; DROP"}).wantStatus(http.StatusUnprocessableEntity)
	ada.send(http.MethodPut, apiPrefix+"/auth/locale", map[string]string{"locale": ""}).wantStatus(http.StatusNoContent)
	if got := ada.session().User.Locale; got != "" {
		t.Fatalf("locale after clearing = %q", got)
	}

	// The language needs a session.
	s.browser().send(http.MethodPut, apiPrefix+"/auth/locale", map[string]string{"locale": "de"}).wantStatus(http.StatusUnauthorized)
}

func TestProblemsFollowAcceptLanguage(t *testing.T) {
	s := start(t)
	anon := s.browser()

	problem := func(header http.Header) (title, detail string) {
		r := anon.sendWith(http.MethodGet, apiPrefix+"/auth/session", nil, header)
		r.wantStatus(http.StatusUnauthorized)
		var p struct {
			Title  string `json:"title"`
			Detail string `json:"detail"`
			Status int    `json:"status"`
		}
		if err := json.Unmarshal(r.body, &p); err != nil || p.Status != http.StatusUnauthorized {
			t.Fatalf("not a problem: %s", r.body)
		}
		return p.Title, p.Detail
	}

	if title, detail := problem(language("en")); title != "Unauthorized" || detail != "Sign in to continue." {
		t.Fatalf("English problem = %q, %q", title, detail)
	}
	if title, detail := problem(language("de-DE,de;q=0.9,en;q=0.8")); title != "Nicht angemeldet" || detail != "Melden Sie sich an, um fortzufahren." {
		t.Fatalf("German problem = %q, %q", title, detail)
	}
	// English first in the list wins over a later German.
	if title, _ := problem(language("en-GB,de;q=0.5")); title != "Unauthorized" {
		t.Fatalf("title = %q, want English", title)
	}

	// A "not found" names the object in German; the machine parts stay.
	ada, _ := s.admin()
	r := ada.sendWith(http.MethodGet, apiPrefix+"/bases/"+uuid.NewString(), nil, language("de"))
	r.wantStatus(http.StatusNotFound)
	var p struct {
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}
	r.into(&p)
	if p.Title != "Nicht gefunden" || !strings.HasSuffix(p.Detail, "nicht gefunden.") {
		t.Fatalf("German not-found = %q, %q", p.Title, p.Detail)
	}
	if got := r.header.Get("Content-Type"); !strings.HasPrefix(got, "application/problem+json") {
		t.Fatalf("content type %q", got)
	}
}

func TestScorecardSentencesFollowAcceptLanguage(t *testing.T) {
	s := start(t)
	ada, _ := s.admin()

	var en, de admin.ScorecardReport
	ada.sendWith(http.MethodGet, adminURL("scorecard"), nil, language("en")).into(&en)
	ada.sendWith(http.MethodGet, adminURL("scorecard"), nil, language("de")).into(&de)
	if len(en.Checks) != len(de.Checks) || len(de.Checks) == 0 {
		t.Fatalf("%d English and %d German rows", len(en.Checks), len(de.Checks))
	}
	for i, row := range de.Checks {
		if row.ID != en.Checks[i].ID || row.Status != en.Checks[i].Status || row.Code != en.Checks[i].Code {
			t.Errorf("row %d changed more than its words: %+v vs %+v", i, row, en.Checks[i])
		}
		// The PostgreSQL finding is a version and a number: the same in both.
		sameDetail := row.Detail == en.Checks[i].Detail && row.ID != "postgres"
		if row.Title == en.Checks[i].Title || row.Why == en.Checks[i].Why || sameDetail {
			t.Errorf("%s is not translated: %+v", row.ID, row)
		}
	}
	if got := scorecardRow(de, "backups"); got.Title != "Backups sind geplant und aktuell" || !strings.HasPrefix(got.Detail, "Backups sind geplant (") {
		t.Errorf("backups in German: %+v", got)
	}
}
