/** The letters that stand for a person: the first of two words, or the first two of one. */
export function initials(name: string): string {
  const parts = name.trim().split(/\s+/).filter(Boolean)
  if (parts.length === 0) return ''
  const letters = (word: string) => Array.from(word)
  if (parts.length === 1)
    return letters(parts[0] ?? '')
      .slice(0, 2)
      .join('')
      .toLocaleUpperCase()
  return `${letters(parts[0] ?? '')[0] ?? ''}${letters(parts[1] ?? '')[0] ?? ''}`.toLocaleUpperCase()
}
