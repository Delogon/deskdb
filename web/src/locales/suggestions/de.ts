import type { SuggestionMessages } from './en'

export const de: SuggestionMessages = {
  // M8-P17
  relationImportTitle: 'Spalten, die Datensätze nennen',
  relationImportColumn:
    '„{column}“ passt zu {target} → {key}: {matched} von {distinct} Werten ({percent} %).',
  relationImportList: 'Die Zellen sind Listen, deshalb wurde jeder Eintrag verglichen.',
  relationImportExamples: 'Ohne Datensatz: {values}',
  relationImportAfter:
    'Der Import behält die Spalte, wie sie ist. Die Tabellenpflege bietet danach an, daraus eine Verknüpfung zu machen.',
  relationReferenceTitle: '„{field}“ sieht wie eine Verknüpfung mit {target} aus',
  relationReferenceBody:
    '{matched} von {distinct} verschiedenen Werten ({percent} %) passen zu {target} → {key}.',
  relationReferenceUnmatched: 'Werte ohne Datensatz: {count}.',
  relationLookupTitle: '„{field}“ sieht wie eine Kopie aus {link} aus',
  relationLookupBody:
    '{equal} von {records} verknüpften Datensätzen ({percent} %) enthalten den Wert von {key}.',
  relationReview: 'Prüfen',
  relationDismiss: 'Verwerfen',
  relationLinkTitle: '„{field}“ zu einer Verknüpfung mit {target} machen',
  relationLookupDialogTitle: '„{field}“ als Nachschlagefeld für {link} → {key} zeigen',
  relationLoading: 'Wird gezählt…',
  relationLinkCounts:
    'Werte mit passendem Datensatz: {matched}. Ohne: {unmatched}. Datensätze mit einem solchen Wert: {rows}.',
  relationUnmatchedList: 'Werte ohne genau einen passenden Datensatz',
  relationMore: 'und {count} weitere',
  relationPersonal: 'Das sind personenbezogene Daten, deshalb werden die Werte nicht angezeigt.',
  relationChoice: 'Was soll mit den Werten ohne Datensatz geschehen?',
  relationCreate: 'Fehlende Datensätze in {target} anlegen ({count})',
  relationEmpty: 'Leer lassen',
  relationShared: 'Ein Wert, den sich mehrere Datensätze teilen, bleibt leer.',
  relationKept:
    'Die alten Werte bleiben als Feld im Papierkorb, „{field} (before conversion)“, und lassen sich zurückholen.',
  relationBackground:
    'Diese Tabelle ist groß: Die Änderung läuft im Hintergrund und lässt sich im Feldmenü abbrechen.',
  relationMakeLink: 'Verknüpfung erstellen',
  relationLookupCounts: 'Übereinstimmend: {equal}. Abweichend: {different}. Leer: {empty}.',
  relationLookupDiffers:
    'Wo sie abweichen, wird ab jetzt der Wert des verknüpften Datensatzes gezeigt.',
  relationLookupSample: '{before} wird zu {after}',
  relationNothing: 'nichts',
  relationMakeLookup: 'Als Nachschlagefeld zeigen',
  relationCancel: 'Abbrechen',
  relationClose: 'Schließen',

  // M8-P18
  fieldTypeHint: 'Vorschlag: {type}',
  fieldTypeHintValues: 'Vorschlag: {type}, {count} Werte',
  fieldTypeTitle: 'Ein Textfeld, das einen anderen Typ haben könnte',
  fieldTypeBody:
    'Alle {filled} ausgefüllten Werte von {records} Datensätzen passen zum Typ „{type}“.',
  fieldTypeBodyValues:
    'Die {filled} ausgefüllten Werte von {records} Datensätzen wiederholen {count} Möglichkeiten: „{type}“ würde passen.',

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

  // M8-P20
  saidHidden: 'Ausgeblendet: {about}.',
  saidShown: 'Wieder eingeblendet: {about}.',
  saidApplied: 'Angewendet: {about}.',
  tabHealth: 'Zustand',
  tabSuggestions: 'Vorschläge ({count})',
  intro:
    'Änderungen, die DeskDB aus Ihren Daten vorschlägt. Nichts ändert sich, bevor Sie einen Vorschlag anwenden.',
  none: 'Keine offenen Vorschläge. DeskDB sucht jede Nacht nach neuen.',
  showHidden: 'Ausgeblendete Vorschläge anzeigen',
  notNow: 'Nicht jetzt',
  never: 'Nie für dieses Feld',
  neverAtAll: 'Nie',
  restore: 'Wieder anzeigen',
  hiddenUntil: 'Ausgeblendet bis {date}.',
  hiddenForGood: 'Ausgeblendet.',
  apply: 'Anwenden',
  preview: 'Vorschau',
  openTable: 'Tabelle öffnen',
  typeDialogTitle: 'Typ von „{field}“ ändern',
  previewHierarchy:
    '„Anwenden“ schaltet die Hierarchie-Option der Verknüpfung ein. Kein Datensatz ändert sich.',
  previewPersonal:
    '„Anwenden“ markiert das Feld als personenbezogen. Mitglieder ohne das Recht, personenbezogene Daten zu sehen, erhalten es dann nicht mehr.',
  previewEmbedding:
    'Schalten Sie das in den Einstellungen des Felds ein. Dabei geht der Text an den KI-Anbieter, was Geld kostet.',
  previewTimeSeries:
    'Wandeln Sie die Tabelle über ihr Menü um. Der Dialog zeigt vorher, was sich ändert.',
  badge: '{count} offene Vorschläge',
  badgeOne: '1 offener Vorschlag',
  pageTaskTracker: 'Eine Seite zur Aufgabenübersicht passt zu diesen Tabellen',
  pageCrm: 'Eine Seite für ein kleines CRM passt zu diesen Tabellen',
  pageInventory: 'Eine Seite für den Lagerbestand passt zu diesen Tabellen',
  pageTimeSeries: 'Eine Seite für Messwerte passt zu diesen Tabellen',
  pageTeamDirectory: 'Eine Seite als Teamverzeichnis passt zu diesen Tabellen',
  pageBody: 'Noch keine Seite zeigt {tables} auf diese Weise.',
  previewPage:
    '„Übernehmen“ öffnet „Neue Seite“ mit dieser Vorlage ausgewählt. Angelegt wird erst, wenn Sie sie wählen.',
  allSuggestions: 'Alle Vorschläge',
}
