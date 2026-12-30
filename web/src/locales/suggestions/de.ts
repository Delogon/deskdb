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
    'Alle {filled} ausgefüllten Werte von {records} Datensätzen passen zum Typ „{type}“. Öffne das Menü des Felds, um die Änderung in der Vorschau zu sehen.',
  fieldTypeBodyValues:
    'Die {filled} ausgefüllten Werte von {records} Datensätzen wiederholen {count} Möglichkeiten: „{type}“ würde passen. Öffne das Menü des Felds, um die Änderung in der Vorschau zu sehen.',

  // M8-P19
}
