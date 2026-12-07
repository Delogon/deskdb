// M7-D17: names that a table of readings is given. A new table called like
// this gets one line that offers the time series type.

const WORDS = [
  'reading',
  'readings',
  'measurement',
  'measurements',
  'log',
  'logs',
  'events',
  'telemetry',
  'sensor',
  'sensors',
  'messwerte',
  'messung',
  'messungen',
  'messdaten',
  'protokoll',
  'protokolle',
  'ereignisse',
  'zählerstände',
  'zaehlerstaende',
  'logbuch',
]

/** True when a table name reads like a log of readings. */
export function looksLikeLogName(name: string): boolean {
  const words = name.toLowerCase().split(/[^\p{L}\p{N}]+/u)
  return words.some((w) => WORDS.includes(w))
}

/**
 * True when a new, empty table looks like a log of readings: a name like one,
 * a date-and-time field and at least one number field (M7-D17).
 */
export function looksLikeReadings(name: string, fieldTypes: readonly string[]): boolean {
  return looksLikeLogName(name) && fieldTypes.includes('dateTime') && fieldTypes.includes('number')
}

/** A duration in seconds, the way a person says it: "5 minutes". */
export function everyText(seconds: number, locale: string): string {
  const unit = (n: number, u: string) =>
    new Intl.NumberFormat(locale, {
      style: 'unit',
      unit: u,
      unitDisplay: 'long',
    }).format(Math.round(n))
  if (seconds < 90) return unit(seconds, 'second')
  if (seconds < 90 * 60) return unit(seconds / 60, 'minute')
  if (seconds < 48 * 3600) return unit(seconds / 3600, 'hour')
  return unit(seconds / 86400, 'day')
}
