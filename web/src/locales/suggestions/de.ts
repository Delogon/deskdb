import type { SuggestionMessages } from './en'

export const de: SuggestionMessages = {
  // M8-P17

  // M8-P18

  // M8-P19
  autoFollowUp: 'Wenn {trigger} zu {value} wird, {field} auf {set} setzen',
  autoFollowUpCheck: 'Wenn {trigger} {value} ist, {field} auf {set} setzen',
  autoDefault: 'Neuen Datensätzen in {field} {set} geben',
  autoReminder: 'An nicht abgeschlossene Datensätze erinnern, deren {date} vorbei ist',
  autoForm: 'Die Personen benachrichtigen, die Formulareinsendungen nachbearbeiten',
  autoSetToday: 'das heutige Datum',
  autoSetNow: 'die aktuelle Uhrzeit',
  autoSetActor: 'die Person, die die Änderung gemacht hat',
  autoSetCreator: 'die Person, die den Datensatz angelegt hat',
  autoSetChecked: 'angehakt',
  autoSetUnchecked: 'nicht angehakt',
  autoSetMember: 'ein bestimmtes Mitglied',
  autoCases: '{cases} von {total} Mal in den letzten {days} Tagen.',
  autoCasesDefault: '{cases} von {total} neuen Datensätzen in den letzten {days} Tagen.',
  autoCasesReminder:
    '{cases} von {total} Datensätzen, deren Datum in den letzten {days} Tagen vorbeiging, waren bis dahin nicht abgeschlossen.',
  autoCasesForm:
    '{cases} von {total} Einsendungen in den letzten {days} Tagen wurden innerhalb einer Stunde von denselben Personen ({people}) bearbeitet.',
  autoPreview: 'Vorschau',
  autoPreviewCount: 'Sie wäre in den letzten 30 Tagen {count}-mal gelaufen.',
  autoPreviewRecipients: 'Namen: {names}',
  autoPreviewNoLabel: 'Datensatz ohne Namen',
  autoCreate: 'Automatisierung anlegen (ausgeschaltet)',
  autoApplyDefault: 'Standardwert setzen',
  autoApplied: 'Der Standardwert ist gesetzt.',
  autoUndo: 'Rückgängig',
  autoDismiss: 'Verwerfen',
  autoDueNote:
    'Läuft einmal für jeden Datensatz, dessen Datum vorbei ist und der die Bedingungen erfüllt, höchstens 500 je Mal.',
}
