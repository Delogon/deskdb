import type { PageMessages } from './en'

export const de: PageMessages = {
  // M8-P03
  pageNotAvailable: 'Für Sie nicht verfügbar',
  pageGone: 'Diese Seite gibt es nicht oder sie ist für Sie nicht verfügbar.',
  pageToBase: 'Zurück zur Base',
  pageEmpty: 'Diese Seite hat noch keine Blöcke.',
  pageBlockBroken: 'Dieser Block konnte nicht angezeigt werden.',
  pageBlockUnknown: 'Diese Art von Block gibt es in dieser Version nicht.',
  pageBlockTimeout: 'Das Laden dieses Blocks hat zu lange gedauert.',
  pageBlockRetry: 'Erneut versuchen',
  pageDrift: 'Dieser Block braucht Aufmerksamkeit',
  pageBlockHeading: 'Überschrift',
  pageBlockText: 'Text',
  pageBlockLinks: 'Links',
  pageBlockGeneric: 'Block',

  // M8-P06

  // M8-P07

  // M8-P08

  // M8-P09

  // M8-N02
  pageBlockTotals: 'Summen',
  totalsField: 'Feld',
  totalsTotal: 'Gesamt',
  totalsPerUnit: 'Je Einheit',
  totalsReference: 'Vom Richtwert',
  totalsOther: 'Weitere Felder',
  totalsOf: 'von {amount}',
  totalsPart: '{name}, Teil {part} von 2',
  totalsNoValue: 'Kein Wert',
  totalsMissing: {
    one: '{count} von {lines} Zeilen hat keinen Wert',
    other: '{count} von {lines} Zeilen haben keinen Wert',
  },
  totalsSkipped: {
    one: '{count} von {lines} Zeilen zählt nicht mit: Ihr fehlt die Menge oder ein verknüpfter Datensatz.',
    other:
      '{count} von {lines} Zeilen zählen nicht mit: Ihnen fehlt die Menge oder ein verknüpfter Datensatz.',
  },
  totalsDivided: 'Geteilt durch {name}: {value}',
  totalsNoDivisor: 'Keine Mengen je Einheit: {name} hat keinen Wert über 0.',
  totalsNoRecord: 'Wählen Sie einen Datensatz, um seine Summen zu sehen.',
  totalsNoLines: 'Dieser Datensatz hat noch keine Zeilen.',
  totalsNoFields: 'Es gibt keine Zahlen zum Summieren.',
  totalsSearch: 'Felder durchsuchen',
  totalsNoMatch: 'Kein Feld passt.',
  totalsFound: { one: '{count} Feld', other: '{count} Felder' },
  totalsShowEmpty: {
    one: '{count} ausgeblendetes Feld anzeigen',
    other: '{count} ausgeblendete Felder anzeigen',
  },
  totalsHideEmpty: 'Leere Felder ausblenden',

  // M8-P11

  // M8-P12

  // M8-P13
}
