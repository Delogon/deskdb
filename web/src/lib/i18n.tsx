import { createContext, type ReactNode, useCallback, useContext, useEffect, useState } from 'react'

export type Locale = 'en' | 'de'

const STORAGE_KEY = 'datenbank_locale'

const en = {
  appName: 'Datenbank',
  skipToContent: 'Skip to main content',
  loading: 'Loading…',
  cancel: 'Cancel',
  save: 'Save',
  create: 'Create',
  delete: 'Delete',
  rename: 'Rename',
  restore: 'Restore',
  purge: 'Delete permanently',
  close: 'Close',
  search: 'Search',
  signOut: 'Sign out',
  signIn: 'Sign in',
  signingIn: 'Signing in…',
  email: 'Email address',
  password: 'Password',
  name: 'Name',
  workspaceName: 'Workspace name',
  setupTitle: 'Set up Datenbank',
  setupSubtitle:
    'Create the first administrator account using the setup token from the server log.',
  setupToken: 'Setup token',
  setupTokenHint: 'Run `datenbank setup` on the server if you need a fresh token.',
  setupSubmit: 'Create admin account',
  creatingAccount: 'Creating account…',
  signInTitle: 'Sign in to Datenbank',
  signInSubtitle: 'Enter your email and password to open your workspaces.',
  basesTitle: 'Bases',
  newBase: 'New base',
  createBaseTitle: 'Create a new base',
  editBaseTitle: 'Edit base',
  baseName: 'Base name',
  baseIcon: 'Icon (emoji)',
  baseColor: 'Colour',
  noBases: 'No bases yet. Create your first base to start organising data.',
  moveToTrash: 'Move to trash',
  trash: 'Trash',
  trashEmpty: 'The trash is empty.',
  trashSubtitle: 'Restore deleted bases, tables, fields, or records, or delete them permanently.',
  tables: 'Tables',
  newTable: 'New table',
  createTableTitle: 'Create a new table',
  tableName: 'Table name',
  addRecord: 'Add record',
  addField: 'Add field',
  createFieldTitle: 'Add a field',
  fieldName: 'Field name',
  fieldType: 'Field type',
  fieldDescription: 'Description',
  deleteSelected: 'Delete selected',
  noRecords: 'No records yet. Add a record to get started.',
  commandPalette: 'Command palette',
  commandPlaceholder: 'Jump to a base, table, or action…',
  noCommands: 'No matching commands.',
  theme: 'Theme',
  themeSystem: 'System theme',
  themeLight: 'Light theme',
  themeDark: 'Dark theme',
  language: 'Language',
  realtimeOpen: 'Live',
  realtimeConnecting: 'Connecting…',
  realtimeRetrying: 'Reconnecting…',
  realtimeIdle: 'Idle',
  realtimeEnded: 'Offline',
  workspace: 'Workspace',
  backToWorkspace: 'All bases',
  viewingNow: 'Viewing',
  kindBase: 'Base',
  kindTable: 'Table',
  kindField: 'Field',
  kindRecord: 'Record',
  saveFailed: 'Could not save change',
  retry: 'Retry',
  gridView: 'Grid view',
  records: 'records',
  saving: 'Saving…',
  filterBasesPlaceholder: 'Filter bases…',
  noMatchingBases: 'No bases match your filter.',
  baseUpdated: 'Base updated',
  baseTrashed: 'Base moved to trash',
  tableCreated: 'Table created',
  fieldAdded: 'Field added',
  recordAdded: 'Record added',
  recordsDeleted: 'Records moved to trash',
  restoredFromTrash: 'Restored from trash',
  purgedFromTrash: 'Deleted permanently',
  fieldTypeText: 'Single line text',
  fieldTypeLongText: 'Long text',
  fieldTypeNumber: 'Number',
  fieldTypeCheckbox: 'Checkbox',
  fieldTypeSingleSelect: 'Single select',
  fieldTypeMultiSelect: 'Multiple select',
  fieldTypeDate: 'Date',
  fieldTypeDateTime: 'Date & time',
  fieldTypeEmail: 'Email',
  fieldTypeUrl: 'URL',
  fieldTypePhone: 'Phone number',
  fieldTypeRating: 'Rating',
  fieldTypeCollaborator: 'Collaborator',
  fieldTypeAutoNumber: 'Auto number',
  fieldTypeCreatedTime: 'Created time',
  fieldTypeLastModifiedTime: 'Last modified time',
  fieldTypeCreatedBy: 'Created by',
  fieldTypeLastModifiedBy: 'Last modified by',
  fieldRichTextToggle: 'Enable rich text formatting',
  fieldRatingMax: 'Maximum rating',
  fieldRatingIcon: 'Icon',
  editFieldTitle: 'Edit field',
  fieldUpdated: 'Field updated',
  fieldDuplicated: 'Field duplicated',
  fieldTrashed: 'Field moved to trash',
  fieldHidden: 'Field hidden in this view',
  hiddenFields: 'hidden',
  showAllFields: 'Show all',
} as const

export type Messages = { [K in keyof typeof en]: string }

const de: Messages = {
  appName: 'Datenbank',
  skipToContent: 'Zum Hauptinhalt springen',
  loading: 'Laden…',
  cancel: 'Abbrechen',
  save: 'Speichern',
  create: 'Erstellen',
  delete: 'Löschen',
  rename: 'Umbenennen',
  restore: 'Wiederherstellen',
  purge: 'Endgültig löschen',
  close: 'Schließen',
  search: 'Suchen',
  signOut: 'Abmelden',
  signIn: 'Anmelden',
  signingIn: 'Anmeldung…',
  email: 'E-Mail-Adresse',
  password: 'Passwort',
  name: 'Name',
  workspaceName: 'Workspace-Name',
  setupTitle: 'Datenbank einrichten',
  setupSubtitle:
    'Erstellen Sie das erste Administratorkonto mit dem Einrichtungs-Token aus dem Server-Protokoll.',
  setupToken: 'Einrichtungs-Token',
  setupTokenHint:
    'Führen Sie `datenbank setup` auf dem Server aus, um ein neues Token zu erhalten.',
  setupSubmit: 'Administratorkonto erstellen',
  creatingAccount: 'Konto wird erstellt…',
  signInTitle: 'Bei Datenbank anmelden',
  signInSubtitle: 'Melden Sie sich mit E-Mail und Passwort an, um Ihre Workspaces zu öffnen.',
  basesTitle: 'Bases',
  newBase: 'Neue Base',
  createBaseTitle: 'Neue Base erstellen',
  editBaseTitle: 'Base bearbeiten',
  baseName: 'Name der Base',
  baseIcon: 'Symbol (Emoji)',
  baseColor: 'Farbe',
  noBases: 'Noch keine Bases vorhanden. Erstellen Sie Ihre erste Base.',
  moveToTrash: 'In den Papierkorb',
  trash: 'Papierkorb',
  trashEmpty: 'Der Papierkorb ist leer.',
  trashSubtitle:
    'Gelöschte Bases, Tabellen, Felder oder Einträge wiederherstellen oder endgültig entfernen.',
  tables: 'Tabellen',
  newTable: 'Neue Tabelle',
  createTableTitle: 'Neue Tabelle erstellen',
  tableName: 'Tabellenname',
  addRecord: 'Eintrag hinzufügen',
  addField: 'Feld hinzufügen',
  createFieldTitle: 'Feld hinzufügen',
  fieldName: 'Feldname',
  fieldType: 'Feldtyp',
  fieldDescription: 'Beschreibung',
  deleteSelected: 'Auswahl löschen',
  noRecords: 'Noch keine Einträge. Fügen Sie den ersten Eintrag hinzu.',
  commandPalette: 'Befehlspalette',
  commandPlaceholder: 'Zu Base, Tabelle oder Aktion springen…',
  noCommands: 'Keine passenden Befehle.',
  theme: 'Design',
  themeSystem: 'Systemdesign',
  themeLight: 'Helles Design',
  themeDark: 'Dunkles Design',
  language: 'Sprache',
  realtimeOpen: 'Live',
  realtimeConnecting: 'Verbinde…',
  realtimeRetrying: 'Neu verbinden…',
  realtimeIdle: 'Bereit',
  realtimeEnded: 'Offline',
  workspace: 'Workspace',
  backToWorkspace: 'Alle Bases',
  viewingNow: 'Aktiv',
  kindBase: 'Base',
  kindTable: 'Tabelle',
  kindField: 'Feld',
  kindRecord: 'Eintrag',
  saveFailed: 'Änderung konnte nicht gespeichert werden',
  retry: 'Erneut versuchen',
  gridView: 'Tabellenansicht',
  records: 'Einträge',
  saving: 'Speichern…',
  filterBasesPlaceholder: 'Bases filtern…',
  noMatchingBases: 'Keine Bases passen zum Filter.',
  baseUpdated: 'Base aktualisiert',
  baseTrashed: 'Base in den Papierkorb verschoben',
  tableCreated: 'Tabelle erstellt',
  fieldAdded: 'Feld hinzugefügt',
  recordAdded: 'Eintrag hinzugefügt',
  recordsDeleted: 'Einträge in den Papierkorb verschoben',
  restoredFromTrash: 'Aus dem Papierkorb wiederhergestellt',
  purgedFromTrash: 'Endgültig gelöscht',
  fieldTypeText: 'Einzeiliger Text',
  fieldTypeLongText: 'Langer Text',
  fieldTypeNumber: 'Zahl',
  fieldTypeCheckbox: 'Kontrollkästchen',
  fieldTypeSingleSelect: 'Einfachauswahl',
  fieldTypeMultiSelect: 'Mehrfachauswahl',
  fieldTypeDate: 'Datum',
  fieldTypeDateTime: 'Datum & Uhrzeit',
  fieldTypeEmail: 'E-Mail',
  fieldTypeUrl: 'URL',
  fieldTypePhone: 'Telefonnummer',
  fieldTypeRating: 'Bewertung',
  fieldTypeCollaborator: 'Mitarbeiter',
  fieldTypeAutoNumber: 'Automatische Nummer',
  fieldTypeCreatedTime: 'Erstellt am',
  fieldTypeLastModifiedTime: 'Geändert am',
  fieldTypeCreatedBy: 'Erstellt von',
  fieldTypeLastModifiedBy: 'Geändert von',
  fieldRichTextToggle: 'Rich-Text-Formatierung aktivieren',
  fieldRatingMax: 'Maximale Bewertung',
  fieldRatingIcon: 'Symbol',
  editFieldTitle: 'Feld bearbeiten',
  fieldUpdated: 'Feld aktualisiert',
  fieldDuplicated: 'Feld dupliziert',
  fieldTrashed: 'Feld in den Papierkorb verschoben',
  fieldHidden: 'Feld in dieser Ansicht ausgeblendet',
  hiddenFields: 'ausgeblendet',
  showAllFields: 'Alle anzeigen',
}

const catalogues: Record<Locale, Messages> = { en, de }

function detectLocale(): Locale {
  try {
    const stored = localStorage.getItem(STORAGE_KEY)
    if (stored === 'en' || stored === 'de') return stored
  } catch {
    // Ignore storage failures.
  }
  if (typeof navigator !== 'undefined' && navigator.language.toLowerCase().startsWith('de')) {
    return 'de'
  }
  return 'en'
}

interface I18nContextValue {
  locale: Locale
  setLocale: (next: Locale) => void
  t: Messages
}

const I18nContext = createContext<I18nContextValue | null>(null)

export function I18nProvider({ children }: { children: ReactNode }) {
  const [locale, setLocaleState] = useState<Locale>(() => detectLocale())

  useEffect(() => {
    document.documentElement.lang = locale
  }, [locale])

  const setLocale = useCallback((next: Locale) => {
    setLocaleState(next)
    try {
      localStorage.setItem(STORAGE_KEY, next)
    } catch {
      // Ignore storage failures.
    }
  }, [])

  return (
    <I18nContext.Provider value={{ locale, setLocale, t: catalogues[locale] }}>
      {children}
    </I18nContext.Provider>
  )
}

export function useI18n(): I18nContextValue {
  const ctx = useContext(I18nContext)
  if (!ctx) {
    throw new Error('useI18n must be used inside I18nProvider')
  }
  return ctx
}
