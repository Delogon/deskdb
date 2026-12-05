package alerts

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Text is the title and the body of a message in one language. The body may
// have several lines. {name} stands for the arg of that name.
type Text struct {
	Title string
	Body  string
}

// Def is what a key says, in both languages, and where in the app its fix is.
type Def struct {
	Key string
	// Path is the page that helps, such as "/admin/backups".
	Path string
	EN   Text
	DE   Text
}

var (
	defsMu sync.RWMutex
	defs   = map[string]Def{}
)

// Define registers the messages of a key. A later Define of the same key
// replaces the earlier one. A module calls it once, in its constructor.
func Define(d Def) {
	defsMu.Lock()
	defer defsMu.Unlock()
	defs[d.Key] = d
}

// Keys of the alerts the server itself raises.
const (
	KeyBackupFailed     = "backup.failed"
	KeyScorecardFailing = "scorecard.failing"
	KeyJobsDead         = "jobs.dead"
)

func init() {
	Define(Def{
		Key: KeyBackupFailed, Path: "/admin/backups",
		EN: Text{
			Title: "A backup failed",
			Body:  "The {trigger} backup that started at {started} failed after {attempts} attempt(s). No new archive was stored.\nTarget: {target}\nError: {error}",
		},
		DE: Text{
			Title: "Ein Backup ist fehlgeschlagen",
			Body:  "Das {trigger} Backup, das um {started} begann, ist nach {attempts} Versuch(en) fehlgeschlagen. Es wurde kein neues Archiv gespeichert.\nZiel: {target}\nFehler: {error}",
		},
	})
	Define(Def{
		Key: KeyScorecardFailing, Path: "/admin/scorecard",
		EN: Text{
			Title: "Setup checks are failing: {count}",
			Body:  "The setup scorecard found {count} check(s) that are failing:\n{items}",
		},
		DE: Text{
			Title: "Einrichtungsprüfungen schlagen fehl: {count}",
			Body:  "Die Einrichtungsprüfung hat {count} fehlschlagende Prüfung(en) gefunden:\n{items}",
		},
	})
	Define(Def{
		Key: KeyJobsDead, Path: "/admin/jobs",
		EN: Text{
			Title: "Background jobs have died: {count}",
			Body:  "{count} background job(s) failed for good after all their attempts. Look at the error of each, then retry or discard it.",
		},
		DE: Text{
			Title: "Hintergrundaufgaben sind gescheitert: {count}",
			Body:  "{count} Hintergrundaufgabe(n) sind nach allen Versuchen endgültig fehlgeschlagen. Sehen Sie sich den Fehler jeder Aufgabe an und wiederholen oder verwerfen Sie sie.",
		},
	})
}

// Message is an alert written in one language.
type Message struct {
	Title string
	Body  string
	// Lines is Body split at line breaks.
	Lines []string
	// Path is the page in the app that helps; empty when unknown.
	Path string
}

var placeholder = regexp.MustCompile(`\{([A-Za-z0-9_]+)\}`)

// Describe writes an alert in the language ("en" or "de"; anything else is
// English). A key nobody Defined shows as itself, with its args as the body.
func Describe(key, lang string, args map[string]any) Message {
	defsMu.RLock()
	d, ok := defs[key]
	defsMu.RUnlock()
	if !ok {
		m := Message{Title: key}
		var parts []string
		for k, v := range args {
			parts = append(parts, fmt.Sprintf("%s: %v", k, v))
		}
		slices.Sort(parts)
		m.Body = strings.Join(parts, "\n")
		m.Lines = splitLines(m.Body)
		return m
	}
	text, suffix := d.EN, ""
	if lang == "de" {
		text, suffix = d.DE, "_de"
	}
	fill := func(s string) string {
		return placeholder.ReplaceAllStringFunc(s, func(p string) string {
			name := p[1 : len(p)-1]
			if suffix != "" {
				if v, ok := args[name+suffix]; ok {
					return fmt.Sprint(v)
				}
			}
			if v, ok := args[name]; ok {
				return fmt.Sprint(v)
			}
			return ""
		})
	}
	m := Message{Title: fill(text.Title), Body: fill(text.Body), Path: d.Path}
	m.Lines = splitLines(m.Body)
	return m
}

func splitLines(s string) []string {
	var out []string
	for line := range strings.SplitSeq(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// LangFromAccept returns "de" when the first English or German language of an
// Accept-Language value (or a language tag) is German, else "en".
func LangFromAccept(v string) string {
	for part := range strings.SplitSeq(v, ",") {
		tag, _, _ := strings.Cut(strings.TrimSpace(part), ";")
		base, _, _ := strings.Cut(strings.ToLower(tag), "-")
		switch base {
		case "de":
			return "de"
		case "en":
			return "en"
		}
	}
	return "en"
}
