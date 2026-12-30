# Translating DeskDB

DeskDB ships in English and German. Every user-visible text is either in a
web catalogue or in one of a few server-side tables, so a new language is
mostly translation work. This page says where the texts live, how to add or
update a language, and which German terms to keep.

## Where the texts are

| Text | Where | How a language is picked |
| --- | --- | --- |
| The web app | `web/src/locales/en.ts` (source), `de.ts` | The person's choice in the app (stored in the browser and, for mail, on the server), else the browser's language, else English |
| E-mails | `internal/mail/templates/NAME.LANG.txt` and `.html`, `footer.LANG.*` | The recipient's stored language (`users.locale`), else English |
| Setup scorecard sentences (admin panel, alert e-mail) | `TitleDE`, `WhyDE` and `FindingsDE` on each check (`internal/scorecard`) | `Accept-Language` of the request; the alert e-mail uses each admin's stored language |
| Error problems (RFC 9457 `title`, `detail`, `errors[].message`) | `internal/httpx/problems_i18n.go` | `Accept-Language` of the request. The web app sends the language chosen in the app |
| Shared view link page | `publicTexts` in `internal/views/links.go` | `Accept-Language` of the request |
| Server log, `deskdb` command line, setup token message, API reference | English only, by design | Operators read the log and the CLI, and the reference documents the API; both are kept in one language so that they can be searched and quoted |

The setup token message in the log (`first account created`, the token line
printed by `deskdb setup`) is English on purpose. The page that asks for the
token is the web app, which is translated.

A server text with no translation stays English; nothing fails. That makes
the tables safe to grow one sentence at a time.

## The web catalogues

- `web/src/locales/en.ts` holds the source: `export const en = { key: 'text' } as const`.
- `web/src/locales/de.ts` is typed `Messages`, which is every key of `en`. A key
  missing from a translation fails `pnpm typecheck`, and so does a key that
  does not exist in English.
- `web/src/locales/index.ts` is the registry. English is bundled. Every other
  catalogue is its own chunk, fetched only when that language is used, so it
  does not count toward the first-load budget (`scripts/check-web-bundle.mjs`).
- A screen that is loaded on demand may keep its texts in a catalogue of its
  own, so that they do not count toward the first load: `web/src/locales/pgaccess/`, `web/src/locales/pages/` and `web/src/locales/suggestions/`
  (`en.ts`, and `de.ts` typed by it). `pnpm typecheck` fails on a missing key.
- Messages may carry `{placeholders}`, filled with `fill(t.key, { name })`.
  A translation must keep every placeholder of the English text.
- Counts use `plural(locale, count, { one, other })`, which follows
  `Intl.PluralRules`; give the forms the language needs. Dates, numbers and
  sizes use `Intl.DateTimeFormat` and `Intl.NumberFormat` with the chosen
  locale, never a fixed format. The first day of the week comes from
  `Intl.Locale`.
- Put a new English text in `en.ts` and its German in `de.ts` in the same
  change, in your block (`// #NN topic`). Do not write text in a component.

### Checks that run in CI

`pnpm i18n:lint` (the web job) runs two checks.

1. `scripts/check-i18n-literals.mjs` reads every `.ts` and `.tsx` file under
   `web/src` with the TypeScript compiler and fails on visible text that is
   not from a catalogue: text between JSX tags, string literals in text
   position, `title`, `aria-label`, `placeholder`, `alt` and similar
   attributes, and `label:`/`title:`/`description:` properties. Text that is
   the same in every language (a key cap such as `Esc`, an example address, a
   code sample) goes in `scripts/i18n-allowlist.json` with a reason. An entry
   that no longer matches anything also fails, so the list cannot rot.
2. `scripts/i18n.mjs check` is the parity report, per locale: keys missing,
   keys that no longer exist in English, placeholders that differ from the
   English text, empty entries, entries still marked `// TODO translate`, and
   whether every locale file is registered in `index.ts` and the other way
   round. It fails on all of these except TODO entries, which it counts.

### Export and import

Translators can work with any JSON-aware tool.

```sh
pnpm i18n:export            # i18n-export/en.json (source) and one file per locale
pnpm i18n:export de fr      # only these locales; a locale without a file starts empty
pnpm i18n:import de i18n-export/de.json
pnpm i18n:check             # the parity report
```

A file is flat: `{ "save": "Speichern", ... }`. Export writes `""` for what a
locale lacks. Import rewrites `web/src/locales/<locale>.ts` in the key order
of the English file. An empty entry keeps the English text and is marked
`// TODO translate`, so the file type-checks and the report can count what is
left. Import warns when a placeholder differs from English and exits with an
error code. It drops the `// #NN` grouping comments of the old file; that is
only layout.

### Adding a language

Say the language is French (`fr`).

1. `pnpm i18n:export fr`, translate `i18n-export/fr.json`, then
   `pnpm i18n:import fr i18n-export/fr.json`. This creates
   `web/src/locales/fr.ts`.
2. Add the one line to `web/src/locales/index.ts` in `localeLoaders`
   (`fr: async () => (await import('./fr')).fr`) and the native name in
   `localeNames`.
3. Run `pnpm i18n:lint` and `pnpm typecheck`.

The language then appears in the language switcher and the command palette.
For the server side, add the same language to:

- `internal/mail/templates`: a `.txt` and a `.html` file per template and for
  the footer, and the code in `internal/mail/templates.go` (`Languages`).
  Loading fails at start if a language lacks a template, so a half-translated
  set cannot ship.
- the scorecard: each check carries its German text (`TitleDE`, `WhyDE`,
  `FindingsDE`) where the module defines it, and `Localize` in
  `internal/scorecard/i18n.go` picks it; a further language needs fields
  like these,
- `problemsDE`/`nounsDE` in `internal/httpx/problems_i18n.go` and
  `publicTexts` in `internal/views/links.go`, as a second table next to the
  German one. Entries are optional; what is missing stays English.

## Server-side language

A person's language is stored as `users.locale` (migration 0038). The web app
sends it with `PUT /api/v1/auth/locale` when the person picks a language, and
once after sign-in when the server has none yet, so mail goes out in the
language they see. It is part of the session (`user.locale`). Unknown or empty
means English. The invitation mail to a person with no account uses the
language the inviter's web app sent with the invitation.

## German style guide and glossary

- Address people formally with "Sie" and the matching forms ("Wählen Sie
  ...", never "Wähle ..."). No "du".
- Use sentence case for labels and buttons, no full stop after labels, a full
  stop after sentences. Quotation marks are „...“.
- Gender-neutral wording where it costs nothing (Mitglieder, Personen); the
  role names below are fixed.
- Keep product and technical names as they are: DeskDB, Webhook, Passkey,
  Snapshot, Backup, API-Token, Kanban, URL, CSV, SMTP, HTTPS.
- Numbers, dates and sizes come from `Intl`, not from the text.

| English | German | Notes |
| --- | --- | --- |
| workspace | Arbeitsbereich | Not "Workspace". |
| base | Base (plural: Bases) | The product term, same as in English. Not "Basis" or "Datenbank". |
| table | Tabelle | The grid view of a table is also "Tabelle". |
| field | Feld | |
| record | Datensatz (plural: Datensätze) | Not "Eintrag"; use "Eintrag" only for a list entry such as the trash or the audit log. |
| view | Ansicht | Kinds: Tabelle, Kanban, Kalender, Galerie, Formular, Liste. |
| form | Formular | |
| attachment | Anhang (plural: Anhänge) | |
| comment | Kommentar | |
| link (record link) | Verknüpfung | "Verknüpfte Datensätze". A web address is "Link". |
| public link | Öffentlicher Link | |
| trash | Papierkorb | "In den Papierkorb verschieben". |
| member | Mitglied | |
| invitation | Einladung | |
| role | Rolle | Owner Inhaber, admin Administrator, editor Bearbeiter, commenter Kommentator, viewer Leser. |
| administrator (instance) | Admin | The admin panel is "Administration". |
| template | Vorlage | |
| automation | Automation (plural: Automationen) | |
| webhook | Webhook | |
| notification | Benachrichtigung | |
| audit log | Protokoll | |
| API token | API-Token | |
| backup | Backup | |
| snapshot | Snapshot | |
| job (background) | Aufgabe | A "dead" job is "tot". |
| sign in / sign out | Anmelden / Abmelden | Not "einloggen". |
| delete / remove | Löschen / Entfernen | "Löschen" for data, "Entfernen" for taking something off a list. |
| restore | Wiederherstellen | |
| group, sort, filter | Gruppieren, Sortieren, Filtern | |
| required / unique | Pflichtfeld / Eindeutig | |
| second factor | Zweiter Faktor | |

When a term is missing from this table, look at how `de.ts` already writes it
(`grep` for the English word's key) and follow that; then add it here.
