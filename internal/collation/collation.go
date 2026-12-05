// Package collation decides how the query engine sorts text (M5-S10,
// docs/OPERATIONS.md "Sorting and collations").
//
// A new database cluster uses the built-in C.UTF-8 provider, so its indexes
// never depend on a C library or ICU version, and its default order is by code
// point: "Zebra" sorts before "apple" and "Ärger" after "Zebra". That is
// right for indexes and wrong for a person looking at a list. The query engine
// therefore sorts user-visible text with an explicit collation chosen from the
// workspace's sort locale: an ICU collation such as "de-x-icu" where the
// server has ICU, and a fixed fallback where it has not.
//
// Names reach SQL only from this package, which takes them from pg_collation
// itself: a locale tag is matched against the catalogue and never written
// into a statement. The query builder then quotes the name as an identifier.
package collation

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/kernel"
)

// DefaultLocale is the sort locale of a workspace that has not chosen one:
// the CLDR root collation.
const DefaultLocale = "und"

// cacheTTL is how long a catalogue or a workspace's locale is reused. A change
// made through this process clears the cache at once; the TTL covers a change
// made by another instance.
const cacheTTL = 30 * time.Second

// tagPattern is a language tag as the database accepts it (BCP 47 without
// extensions): a language and up to three subtags.
var tagPattern = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$`)

// Normalize returns a locale tag in the case PostgreSQL names ICU collations
// in: language lower case, script capitalised, region upper case.
func Normalize(tag string) (string, error) {
	tag = strings.TrimSpace(strings.ReplaceAll(tag, "_", "-"))
	if len(tag) > 35 || !tagPattern.MatchString(tag) {
		return "", kernel.Invalid("Enter a language such as \"de\", \"en-GB\" or \"und\" (no language: the standard order).")
	}
	parts := strings.Split(tag, "-")
	parts[0] = strings.ToLower(parts[0])
	for i := 1; i < len(parts); i++ {
		switch p := parts[i]; {
		case len(p) == 4 && letters(p):
			parts[i] = strings.ToUpper(p[:1]) + strings.ToLower(p[1:])
		case len(p) == 2 && letters(p):
			parts[i] = strings.ToUpper(p)
		}
	}
	return strings.Join(parts, "-"), nil
}

func letters(s string) bool {
	for _, r := range s {
		if !unicode.IsLetter(r) {
			return false
		}
	}
	return true
}

// Catalogue is what the server offers: the names of its ICU collations, and
// the fallback that stands in for them when it has none.
type Catalogue struct {
	// ICU holds the names of the deterministic ICU collations usable in the
	// database's encoding, such as "de-DE-x-icu".
	ICU map[string]bool
	// Fallback is the collation used when there is no ICU: "pg_c_utf8" (the
	// built-in provider, PostgreSQL 17 and later) or "C".
	Fallback string
}

// HasICU reports whether any ICU collation is available.
func (c Catalogue) HasICU() bool { return len(c.ICU) > 0 }

// Resolve picks the collation for a locale tag: the most specific ICU
// collation that exists ("de-AT-x-icu", then "de-x-icu"), else the root
// collation, else the fallback. The second result tells whether the locale
// itself, and not a more general one, was found. The name is always one the
// catalogue holds.
func (c Catalogue) Resolve(tag string) (name string, exact bool) {
	tag, err := Normalize(tag)
	if err != nil {
		name, _ = c.Resolve(DefaultLocale)
		return name, false
	}
	if c.HasICU() {
		parts := strings.Split(tag, "-")
		for n := len(parts); n > 0; n-- {
			candidate := strings.Join(parts[:n], "-") + "-x-icu"
			if c.ICU[candidate] {
				return candidate, n == len(parts)
			}
		}
		if c.ICU["und-x-icu"] {
			return "und-x-icu", tag == DefaultLocale
		}
	}
	return c.Fallback, false
}

// Resolver reads the catalogue and the workspaces' locales from the database.
type Resolver struct {
	pool *pgxpool.Pool

	mu         sync.Mutex
	catalogue  Catalogue
	loadedAt   time.Time
	workspaces map[uuid.UUID]cached
}

type cached struct {
	name string
	at   time.Time
}

// NewResolver creates a resolver.
func NewResolver(pool *pgxpool.Pool) *Resolver {
	return &Resolver{pool: pool, workspaces: map[uuid.UUID]cached{}}
}

// LoadCatalogue reads the collations the server offers.
func LoadCatalogue(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}) (Catalogue, error) {
	rows, err := q.Query(ctx, `
		SELECT c.collname, c.collprovider::text
		FROM pg_collation c
		WHERE c.collisdeterministic
		  AND c.collencoding IN (-1, (SELECT encoding FROM pg_database WHERE datname = current_database()))
		  AND (c.collprovider = 'i' OR c.collname IN ('pg_c_utf8', 'C'))`)
	if err != nil {
		return Catalogue{}, fmt.Errorf("collation: read catalogue: %w", err)
	}
	defer rows.Close()
	cat := Catalogue{ICU: map[string]bool{}, Fallback: "C"}
	for rows.Next() {
		var name, provider string
		if err := rows.Scan(&name, &provider); err != nil {
			return Catalogue{}, fmt.Errorf("collation: scan catalogue: %w", err)
		}
		switch {
		case provider == "i":
			cat.ICU[name] = true
		case name == "pg_c_utf8":
			cat.Fallback = name
		}
	}
	return cat, rows.Err()
}

// Catalogue returns the server's collations, read at most once per cacheTTL.
func (r *Resolver) Catalogue(ctx context.Context) (Catalogue, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.catalogue.Fallback != "" && time.Since(r.loadedAt) < cacheTTL {
		return r.catalogue, nil
	}
	cat, err := LoadCatalogue(ctx, r.pool)
	if err != nil {
		return Catalogue{}, err
	}
	r.catalogue, r.loadedAt = cat, time.Now()
	return cat, nil
}

// ForLocale returns the collation to sort a locale's text with.
func (r *Resolver) ForLocale(ctx context.Context, tag string) (string, error) {
	cat, err := r.Catalogue(ctx)
	if err != nil {
		return "", err
	}
	name, _ := cat.Resolve(tag)
	return name, nil
}

// ForWorkspace returns the collation to sort a workspace's text with.
func (r *Resolver) ForWorkspace(ctx context.Context, workspaceID uuid.UUID) (string, error) {
	r.mu.Lock()
	hit, ok := r.workspaces[workspaceID]
	r.mu.Unlock()
	if ok && time.Since(hit.at) < cacheTTL {
		return hit.name, nil
	}
	var tag string
	err := r.pool.QueryRow(ctx, `SELECT sort_locale FROM deskdb.workspaces WHERE id = $1`, workspaceID).Scan(&tag)
	if errors.Is(err, pgx.ErrNoRows) {
		tag = DefaultLocale
	} else if err != nil {
		return "", fmt.Errorf("collation: read sort locale: %w", err)
	}
	name, err := r.ForLocale(ctx, tag)
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	r.workspaces[workspaceID] = cached{name, time.Now()}
	r.mu.Unlock()
	return name, nil
}

// Forget drops what is remembered about a workspace, after its locale changed.
func (r *Resolver) Forget(workspaceID uuid.UUID) {
	r.mu.Lock()
	delete(r.workspaces, workspaceID)
	r.mu.Unlock()
}

// Validate normalises a locale an owner chose and refuses one the server
// cannot honour: with ICU, a language it has no collation for.
func (r *Resolver) Validate(ctx context.Context, tag string) (string, error) {
	tag, err := Normalize(tag)
	if err != nil {
		return "", err
	}
	cat, err := r.Catalogue(ctx)
	if err != nil {
		return "", err
	}
	if tag == DefaultLocale || !cat.HasICU() {
		return tag, nil
	}
	parts := strings.Split(tag, "-")
	if !cat.ICU[parts[0]+"-x-icu"] {
		// No collation of its own for the language, not even a regional one.
		for name := range cat.ICU {
			if strings.HasPrefix(name, parts[0]+"-") {
				return tag, nil
			}
		}
		return "", kernel.Invalid("This server has no sort order for the language \"" + parts[0] + "\".")
	}
	return tag, nil
}
