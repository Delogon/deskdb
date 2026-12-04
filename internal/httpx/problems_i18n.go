package httpx

import (
	"bytes"
	"encoding/json"
	"mime"
	"net/http"
	"strconv"
	"strings"
)

// Problem details are written in English by the modules. A request that
// prefers German (Accept-Language) gets the title and detail translated here
// on the way out: the status titles, the "X not found" family, and the
// messages people meet most. A message without an entry stays English, which
// keeps the API usable; add the German sentence to problemsDE when one turns
// up. Machine-readable parts (type, status, request_id, error locations) are
// never touched. Adding another language is one more table, see
// docs/TRANSLATING.md.

var statusTitlesDE = map[int]string{
	http.StatusBadRequest:            "Ungültige Anfrage",
	http.StatusUnauthorized:          "Nicht angemeldet",
	http.StatusForbidden:             "Nicht erlaubt",
	http.StatusNotFound:              "Nicht gefunden",
	http.StatusMethodNotAllowed:      "Methode nicht erlaubt",
	http.StatusNotAcceptable:         "Nicht akzeptabel",
	http.StatusConflict:              "Konflikt",
	http.StatusGone:                  "Nicht mehr verfügbar",
	http.StatusPreconditionFailed:    "Vorbedingung fehlgeschlagen",
	http.StatusRequestEntityTooLarge: "Anfrage zu groß",
	http.StatusUnsupportedMediaType:  "Medientyp nicht unterstützt",
	http.StatusUnprocessableEntity:   "Ungültige Eingabe",
	http.StatusTooManyRequests:       "Zu viele Anfragen",
	http.StatusInternalServerError:   "Interner Serverfehler",
	http.StatusBadGateway:            "Fehlerhaftes Gateway",
	http.StatusServiceUnavailable:    "Dienst nicht verfügbar",
	http.StatusGatewayTimeout:        "Gateway-Zeitüberschreitung",
}

// nounsDE names the objects "X not found" can be about.
var nounsDE = map[string]string{
	"account": "Konto", "attachment": "Anhang", "attachments": "Anhänge", "attachment field": "Anhangsfeld",
	"attachment file": "Anhangsdatei", "authenticator app": "Authentifizierungs-App", "automation": "Automatisierung",
	"backup archive": "Backup-Archiv", "backup": "Backup", "base": "Base", "comment": "Kommentar", "delivery": "Zustellung",
	"download link": "Download-Link", "field conversion": "Feldumwandlung", "field": "Feld", "form": "Formular",
	"identity": "Identität", "invitation": "Einladung", "job": "Aufgabe", "member": "Mitglied", "notification": "Benachrichtigung",
	"page": "Seite", "passkey": "Passkey", "record trash entry": "Papierkorb-Eintrag", "record": "Datensatz", "run": "Ausführung",
	"setting": "Einstellung", "sign-in provider": "Anmeldeanbieter", "snapshot": "Snapshot", "table": "Tabelle",
	"thumbnail": "Vorschaubild", "token": "Token", "trash entry": "Papierkorb-Eintrag", "unsubscribe link": "Abmelde-Link",
	"user": "Benutzer", "view": "Ansicht", "view's table": "Tabelle der Ansicht", "webhook": "Webhook", "workspace": "Arbeitsbereich",
}

var problemsDE = map[string]string{
	"Sign in to continue.":                                                                           "Melden Sie sich an, um fortzufahren.",
	"The server could not process the request.":                                                      "Der Server konnte die Anfrage nicht verarbeiten.",
	"Too many requests. Try again later.":                                                            "Zu viele Anfragen. Versuchen Sie es später erneut.",
	"too many attempts; try again later":                                                             "Zu viele Versuche. Versuchen Sie es später erneut.",
	"Cross-origin request refused.":                                                                  "Anfrage von einer fremden Herkunft abgelehnt.",
	"Email or password is incorrect.":                                                                "E-Mail-Adresse oder Passwort ist falsch.",
	"The password is not right.":                                                                     "Das Passwort ist nicht richtig.",
	"This account is disabled.":                                                                      "Dieses Konto ist deaktiviert.",
	"This sign-in has expired. Sign in again.":                                                       "Diese Anmeldung ist abgelaufen. Melden Sie sich erneut an.",
	"Sign-in did not complete. Try again.":                                                           "Die Anmeldung wurde nicht abgeschlossen. Versuchen Sie es erneut.",
	"That did not work. Check the code and try again.":                                               "Das hat nicht funktioniert. Prüfen Sie den Code und versuchen Sie es erneut.",
	"This passkey did not sign you in. Try another way.":                                             "Mit diesem Passkey war keine Anmeldung möglich. Versuchen Sie einen anderen Weg.",
	"The setup token is not valid. Run `deskdb setup` on the server to get a new one.":               "Das Einrichtungs-Token ist ungültig. Führen Sie `deskdb setup` auf dem Server aus, um ein neues zu erhalten.",
	"Registration is closed. Ask for an invitation.":                                                 "Die Registrierung ist geschlossen. Bitten Sie um eine Einladung.",
	"Your role does not allow this.":                                                                 "Ihre Rolle erlaubt das nicht.",
	"Your role in this workspace does not allow this.":                                               "Ihre Rolle in diesem Arbeitsbereich erlaubt das nicht.",
	"This API token's scope does not allow this.":                                                    "Der Geltungsbereich dieses API-Tokens erlaubt das nicht.",
	"API tokens cannot do this. Sign in to the web app instead.":                                     "Das ist mit API-Tokens nicht möglich. Melden Sie sich stattdessen in der Web-App an.",
	"Only an owner can invite an owner.":                                                             "Nur ein Inhaber kann einen Inhaber einladen.",
	"Only an owner can remove an owner.":                                                             "Nur ein Inhaber kann einen Inhaber entfernen.",
	"Only its author can change a comment.":                                                          "Nur der Autor kann einen Kommentar ändern.",
	"Only its author or an admin can delete a comment.":                                              "Nur der Autor oder ein Admin kann einen Kommentar löschen.",
	"This address already has an open invitation. Resend it instead.":                                "Für diese Adresse gibt es bereits eine offene Einladung. Senden Sie sie stattdessen erneut.",
	"This invitation was sent to another email address. Sign in with that address to accept it.":     "Diese Einladung wurde an eine andere E-Mail-Adresse gesendet. Melden Sie sich mit dieser Adresse an, um sie anzunehmen.",
	"Enter a valid email address.":                                                                   "Geben Sie eine gültige E-Mail-Adresse ein.",
	"Choose owner, admin, editor, commenter or viewer.":                                              "Wählen Sie Inhaber, Admin, Bearbeiter, Kommentator oder Leser.",
	"The cursor is not valid.":                                                                       "Der Cursor ist ungültig.",
	"The id is not a valid identifier.":                                                              "Die ID ist keine gültige Kennung.",
	"The record id is not a record id.":                                                              "Die Datensatz-ID ist keine Datensatz-ID.",
	"The URL is not valid.":                                                                          "Die URL ist ungültig.",
	"The view configuration is not valid.":                                                           "Die Konfiguration der Ansicht ist ungültig.",
	"The field options are not valid.":                                                               "Die Feldoptionen sind ungültig.",
	"The formula options are not valid.":                                                             "Die Formeloptionen sind ungültig.",
	"The link options are not valid.":                                                                "Die Link-Optionen sind ungültig.",
	"The passkey answer is not valid.":                                                               "Die Passkey-Antwort ist ungültig.",
	"The import has too many rows (maximum 50,000).":                                                 "Der Import hat zu viele Zeilen (höchstens 50.000).",
	"The import has too many columns (maximum 200).":                                                 "Der Import hat zu viele Spalten (höchstens 200).",
	"The import file is too large (maximum 25 MiB).":                                                 "Die Importdatei ist zu groß (höchstens 25 MiB).",
	"Upload a CSV or XLSX file, or paste spreadsheet rows to import.":                                "Laden Sie eine CSV- oder XLSX-Datei hoch oder fügen Sie Tabellenzeilen zum Importieren ein.",
	"Unknown base template.":                                                                         "Unbekannte Base-Vorlage.",
	"Two records in the request have the same id.":                                                   "Zwei Datensätze in der Anfrage haben dieselbe ID.",
	"This field type cannot enforce unique values.":                                                  "Dieser Feldtyp kann keine eindeutigen Werte erzwingen.",
	"This field type cannot be marked as required.":                                                  "Dieser Feldtyp kann nicht als Pflichtfeld markiert werden.",
	"The order must contain every item exactly once.":                                                "Die Reihenfolge muss jeden Eintrag genau einmal enthalten.",
	"The field no longer exists and cannot be restored.":                                             "Das Feld existiert nicht mehr und kann nicht wiederhergestellt werden.",
	"A recipient is not a member of the workspace.":                                                  "Ein Empfänger ist kein Mitglied des Arbeitsbereichs.",
	"A comment can be at most 20,000 characters long.":                                               "Ein Kommentar darf höchstens 20.000 Zeichen lang sein.",
	"A schedule trigger needs a schedule.":                                                           "Ein Zeitplan-Auslöser braucht einen Zeitplan.",
	"A password can only be stored with a secret key on the server: set DESKDB_SECRET_KEY.":          "Ein Passwort kann nur mit einem geheimen Schlüssel auf dem Server gespeichert werden: Setzen Sie DESKDB_SECRET_KEY.",
	"A secret can only be stored with a secret key on the server: set DESKDB_SECRET_KEY.":            "Ein Geheimnis kann nur mit einem geheimen Schlüssel auf dem Server gespeichert werden: Setzen Sie DESKDB_SECRET_KEY.",
	"Webhooks need a secret key on the server to keep their signing secrets: set DESKDB_SECRET_KEY.": "Webhooks brauchen einen geheimen Schlüssel auf dem Server, um ihre Signaturgeheimnisse zu speichern: Setzen Sie DESKDB_SECRET_KEY.",
	"validation failed":                                                                              "Die Eingabe ist ungültig.",
	"unexpected property":                                                                            "Unerwartete Eigenschaft.",
}

// localizeProblemText translates one detail or message. It returns the text
// unchanged when it has no translation.
func localizeProblemText(text string) string {
	if de, ok := problemsDE[text]; ok {
		return de
	}
	if what, ok := strings.CutSuffix(text, " not found"); ok {
		if noun, ok := nounsDE[what]; ok {
			return noun + " nicht gefunden."
		}
	}
	return text
}

// prefersGerman reports whether the first English or German entry of an
// Accept-Language header is German.
func prefersGerman(header string) bool {
	for _, part := range strings.Split(header, ",") {
		tag, _, _ := strings.Cut(strings.TrimSpace(part), ";")
		base, _, _ := strings.Cut(strings.ToLower(tag), "-")
		switch base {
		case "de":
			return true
		case "en":
			return false
		}
	}
	return false
}

// LocalizeProblems translates problem details for a request that prefers
// German. Other requests, and every response that is not a problem, pass
// through untouched and unbuffered.
func LocalizeProblems(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !prefersGerman(r.Header.Get("Accept-Language")) {
			next.ServeHTTP(w, r)
			return
		}
		lw := &problemWriter{ResponseWriter: w}
		next.ServeHTTP(lw, r)
		lw.finish()
	})
}

type problemWriter struct {
	http.ResponseWriter
	status  int
	problem bool
	buf     bytes.Buffer
}

func (w *problemWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	mediaType, _, _ := mime.ParseMediaType(w.Header().Get("Content-Type"))
	w.problem = status >= 400 && mediaType == "application/problem+json"
	if !w.problem {
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *problemWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if !w.problem {
		return w.ResponseWriter.Write(p)
	}
	return w.buf.Write(p)
}

// Unwrap exposes the writer underneath, as http.ResponseController expects.
func (w *problemWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// finish sends a buffered problem, translated.
func (w *problemWriter) finish() {
	if !w.problem {
		return
	}
	body := w.buf.Bytes()
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err == nil {
		if title, ok := doc["title"].(string); ok {
			if de, ok := statusTitlesDE[w.status]; ok && title == http.StatusText(w.status) {
				doc["title"] = de
			}
		}
		if detail, ok := doc["detail"].(string); ok {
			doc["detail"] = localizeProblemText(detail)
		}
		if errs, ok := doc["errors"].([]any); ok {
			for _, e := range errs {
				if m, ok := e.(map[string]any); ok {
					if msg, ok := m["message"].(string); ok {
						m["message"] = localizeProblemText(msg)
					}
				}
			}
		}
		if out, err := json.Marshal(doc); err == nil {
			body = out
		}
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.ResponseWriter.WriteHeader(w.status)
	_, _ = w.ResponseWriter.Write(body)
}
