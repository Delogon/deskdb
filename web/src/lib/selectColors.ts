import type { Messages } from './i18n'

export interface SelectColor {
  readonly hex: string
  /** The catalogue key of the colour's name. */
  readonly name: keyof Messages
}

// These swatches contrast at least 3:1 against both grid chip backgrounds.
// Option labels use the theme text color.
export const SELECT_COLORS: readonly SelectColor[] = [
  { hex: '#3b6ded', name: 'selectColorBlue' },
  { hex: '#178740', name: 'selectColorGreen' },
  { hex: '#b36010', name: 'selectColorAmber' },
  { hex: '#da3636', name: 'selectColorRed' },
  { hex: '#9150eb', name: 'selectColorPurple' },
  { hex: '#127f9b', name: 'selectColorTeal' },
  { hex: '#cd3a77', name: 'selectColorPink' },
  { hex: '#69778c', name: 'selectColorSlate' },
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
export function selectColorName(hex: string, t: Messages): string {
  const found = SELECT_COLORS.find((c) => c.hex.toLowerCase() === hex.toLowerCase())
  if (!found) return hex
  return t[found.name]
}
