/**
 * Shared Tailwind class strings. Each constant is the exact string that was
 * copied across components, so migrating a file to one changes no pixels.
 */

/** Focus ring used by most buttons and links. */
export const focusRing =
  'focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'

/** Compact input used in modals and settings sections. */
export const inputCompact =
  'w-full rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1.5 text-sm'

/** Full-size input used on sign-in, sign-up and invite pages. */
export const inputLarge =
  'w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'

/** Full-size input with a tight outline offset (dialogs). */
export const inputDialog =
  'w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]'

/** Primary button in modals (white label). */
export const buttonPrimary =
  'inline-flex items-center gap-1.5 rounded-md bg-[var(--db-accent)] px-3 py-1.5 text-sm font-medium text-[var(--db-accent-text)] transition-opacity hover:opacity-90 disabled:opacity-50 aria-disabled:cursor-default aria-disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'

/** Primary button that uses the accent text colour. */
export const buttonPrimaryAccent =
  'inline-flex items-center gap-1.5 rounded-md bg-[var(--db-accent)] px-3 py-1.5 text-sm font-medium text-[var(--db-accent-text)] transition-opacity hover:opacity-90 disabled:opacity-50 aria-disabled:cursor-default aria-disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'

/** Bordered quiet button in modals. */
export const buttonQuiet =
  'inline-flex items-center gap-1.5 rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-1.5 text-sm font-medium transition-colors hover:bg-[var(--db-surface-hover)] disabled:opacity-50 aria-disabled:cursor-default aria-disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'

/** Bordered secondary button for dialog footers. */
export const buttonSecondary =
  'rounded-lg border border-[var(--db-border)] px-3.5 py-2 text-sm font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-60 aria-disabled:cursor-default aria-disabled:opacity-60'

/** Small square icon button. */
export const buttonIcon =
  'inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'

/** Destructive bordered button. */
export const buttonDanger =
  'rounded-lg border border-[var(--db-danger)]/40 px-4 py-2 text-sm font-medium text-[var(--db-danger)] hover:bg-[var(--db-danger)]/10 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-danger)] disabled:opacity-60 aria-disabled:cursor-default aria-disabled:opacity-60'
