# Accessibility

Status: issue #87 of milestone M4. DeskDB aims at WCAG 2.2 level AA in the records grid and the
core flows, and offers a screen reader mode for the grid. This file is the conformance
statement, the record of what was tested, and the list of known gaps.

## 1. Conformance statement

DeskDB **partially conforms** to WCAG 2.2 level AA. "Partially" means the automated checks below
pass with no serious or critical violation on every core flow, the grid follows the ARIA grid
pattern, and the criteria listed in section 4 are met by design, but the product has **not yet
been audited by a person using a screen reader** (section 3). Until that audit, no claim of full
conformance is made.

Core flows in scope: sign in (with a second factor), create a base and a table, edit in the
grid, the record drawer, filters and sorts, forms (build and fill), comments, notifications,
sharing, members and permissions, and the admin panel.

## 2. What the grid does

The grid is a real `<table role="grid">` with explicit row, column header and grid cell roles
(the cells are positioned with CSS for virtualisation, which drops implicit table roles in some
browsers, so the roles are explicit).

| Feature | Behaviour |
| --- | --- |
| Roving focus | One cell is in the tab order (`tabindex="0"`), the others are `-1`. Arrow keys, Home/End, Ctrl+Home/End, Page Up/Down, and Tab/Shift+Tab move between cells (not in lists on a page, see below). |
| Lists on a page | A list or view block of a page is one stop in the tab order: `Tab` and `Shift+Tab` leave it, the arrow keys move between cells, and `Space` opens the record of the focused cell. The expand and resize buttons are not tab stops there. |
| Menus | Every menu button opens with `Enter`, `Space`, `Down` or `Up` (last item), moves with the arrows, `Home` and `End`, and closes with `Escape` (focus returns to the button) or `Tab`. |
| Counts and indexes | `aria-rowcount` is the number of records plus group rows plus the header, also when only part of the records is loaded. Every row has `aria-rowindex` and every cell `aria-colindex`, so a virtualised grid reads as the full table. |
| Edit announced | A committed edit is announced in a polite live region: "Notes, row 3, updated to ...". Fill and paste announce a count. |
| Read-only | `aria-readonly` on read-only cells; `aria-invalid` and a described-by link on cells whose save failed. |
| Keyboard help | `F1` or `Ctrl+/` (and the **Keyboard shortcuts** item of the toolbar's **More toolbar actions** menu) open a dialog listing every shortcut. |
| Focus visible | Two pixel accent outline (2.4.7, 2.4.13). The sticky header is accounted for when scrolling (`scrollPaddingStart`), so a focused row is not hidden under it (2.4.11). |
| Target size | Every control in the grid is at least 24 by 24 CSS pixels (2.5.8), including the row checkboxes, the expand button, the column menu and the resize handle. |
| Dragging (2.5.7) | Fill handle: `Ctrl+D` (down) and `Ctrl+R` (right) fill the selection from its first row or column. Column reorder: `Alt+Shift+Left/Right` on a cell, `Alt+Shift+Left/Right` on the column menu button (plain `Alt+Left/Right` is swallowed there, so the browser does not go back), and the "Move left" and "Move right" items of the column menu. Column resize: arrow keys on the resize handle, Enter fits to content. |

## 3. Screen reader mode

A per-device setting, **Account > Accessibility > Screen reader mode** (also a checkable entry in the account menu behind your initials in the header), and a **Screen reader mode** item in the grid toolbar's
**More toolbar actions** menu. It is stored in the browser (localStorage key `screen-reader-mode`), like the theme
and the language: it has to apply before sign-in and on one device only, so no server column or
migration is used.

The grid then renders as a plain, **paged, non-virtualised** table (25 records per page):

- a caption with the range shown ("Showing records 26 to 50 of 120"),
- real `<th scope="col">` headers and the primary field as `<th scope="row">`,
- empty cells read "Empty", checkboxes read "Checked" or "Not checked",
- Previous and next page buttons with "Page 2 of 5"; Next at the end of the loaded records loads more,
- a polite live region that summarises changes arriving from realtime, coalesced after 400 ms:
  "Records changed: 1 added, 2 updated",
- editing through the record drawer (one button per row), which is the accessible editor.

**Offer.** A screen reader cannot be detected reliably by a page, and trying would be a privacy
leak. DeskDB therefore offers the mode in two ways only: the always-present toolbar menu item and the
Account setting, plus a dismissible banner when the operating system reports forced colours
(Windows high contrast), a setting many screen reader users have on.

### Tested with

| What | Result |
| --- | --- |
| axe-core 4.11 through `@axe-core/playwright`, Chromium, light and dark theme | Zero serious or critical violations on every core flow (`web/e2e/a11y.spec.ts`) and in the page editor (`web/e2e/page-editor.spec.ts`). |
| Playwright keyboard checks | Menus, leaving a list on a page, fill down, column move, focus not under the sticky header, 24 by 24 targets, table picker at 768 pixels. |
| Vitest and Testing Library | Roles and indexes, live-region announcements, paging, shortcuts. |
| NVDA, JAWS, VoiceOver, TalkBack | **Not yet tested.** The environment that built this had no screen reader. This must be done by a person before the conformance statement is raised from "partial". |

Suggested manual protocol per screen reader: sign in, open a table with at least 30 records,
move with the arrow keys and confirm that column header, row number and value are read; edit
a cell and confirm the announcement; turn on screen reader mode and read a row with the table
commands (NVDA: Ctrl+Alt+arrows, JAWS: Ctrl+Alt+arrows, VoiceOver: VO+arrows in table
navigation); change a record from a second tab and confirm the live-region summary.

## 4. Other criteria

- **Contrast (1.4.3, 1.4.11).** Text and accent colours are at least 4.5:1 against their
  surfaces in both themes (computed for every token pair). Form control borders use the
  `--db-control-border` token, at least 3:1 in both themes. Select option colours are at least
  3:1 against the chip background, and their labels use the theme text colour. Focus rings use
  the accent colour.
- **Not by colour alone (1.4.1).** Status, errors and required fields carry text or an icon, the
  active table tab an underline, selected rows a checkbox.
- **Reduced motion (2.3.3).** `prefers-reduced-motion: reduce` turns off transitions and
  animations and smooth scrolling.
- **Dialogs (2.4.3).** Dialogs use the native modal `<dialog>`, which traps focus, labels the dialog
  by its title and restores focus to the opener on close.
- **Forms (3.3.1, 3.3.3).** Form view fields describe their error with `aria-describedby` and
  `aria-invalid`; the sign-in and second factor steps announce the error (`role="alert"`) and
  link it to their fields.
- **Skip link, landmarks, language.** A skip link to the main content, landmarks for header,
  navigation and main, and `lang` follows the chosen language.

## 5. Known gaps

- No manual audit with NVDA, JAWS, VoiceOver or TalkBack yet (section 3).
- Screen reader mode shows groups as plain rows without the group headers, and editing goes
  through the record drawer instead of inline.
- The grid's find-in-page match highlight uses colour and a ring; the live region does not
  announce the number of matches.
- Sign-up, setup and reset-password errors are announced as alerts but not yet linked to a
  single field, because the server reports them for the form as a whole.
- Popups that open over the grid (the views panel, menus) are not modal: the part of the grid
  they cover is still reachable by keyboard.
- Touch target sizes in the admin panel and the rich text editor toolbar are checked by axe
  only; they were not measured by hand.
- The kanban view moves cards with a select on each card (2.5.7); that select was not part of the grid work and is only covered by the axe scan.

## 6. Running the checks

`pnpm e2e` runs the accessibility project after the smoke flow. To run only it against a server
that already went through the first-run setup: `pnpm --filter @deskdb/web exec playwright test
--project=a11y`.
