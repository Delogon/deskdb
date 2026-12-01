import type { Locale } from './i18n'

export interface SelectColor {
  readonly hex: string
  readonly en: string
  readonly de: string
}

// These swatches contrast at least 3:1 against both grid chip backgrounds.
// Option labels use the theme text color.
export const SELECT_COLORS: readonly SelectColor[] = [
  { hex: '#3b6ded', en: 'Blue', de: 'Blau' },
  { hex: '#178740', en: 'Green', de: 'Grün' },
  { hex: '#b36010', en: 'Amber', de: 'Bernstein' },
  { hex: '#da3636', en: 'Red', de: 'Rot' },
  { hex: '#9150eb', en: 'Purple', de: 'Violett' },
  { hex: '#127f9b', en: 'Teal', de: 'Türkis' },
  { hex: '#cd3a77', en: 'Pink', de: 'Pink' },
  { hex: '#69778c', en: 'Slate', de: 'Schiefer' },
] as const

export const DEFAULT_SELECT_COLOR = SELECT_COLORS[0]?.hex ?? '#3b6ded'

// selectColorFor picks the colour a new option gets: the palette is walked in
// order, so a freshly added list is colourful without anybody choosing.
export function selectColorFor(index: number): string {
  return SELECT_COLORS[index % SELECT_COLORS.length]?.hex ?? DEFAULT_SELECT_COLOR
}

// selectColorAfter returns the palette colour that follows the given one, and
// falls back to the colour at the given index for a hex outside the palette.
export function selectColorAfter(hex: string, index = 0): string {
  const current = SELECT_COLORS.findIndex((c) => c.hex.toLowerCase() === hex.toLowerCase())
  return current >= 0 ? selectColorFor(current + 1) : selectColorFor(index)
}

// selectColorName names a stored colour for a reader. A hex that is not in the
// palette (an older option, or one set through the API) is shown as it is.
export function selectColorName(hex: string, locale: Locale): string {
  const found = SELECT_COLORS.find((c) => c.hex.toLowerCase() === hex.toLowerCase())
  if (!found) return hex
  return locale === 'de' ? found.de : found.en
}
