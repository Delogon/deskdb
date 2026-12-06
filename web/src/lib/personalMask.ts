// A masked value (M6-A20): the server says that a value exists and nothing of
// it, as { masked: true }. The grid shows a fixed placeholder of constant
// length, so the length of the value is not told either.
export const MASKED_PLACEHOLDER = '••••••'

export function isMasked(value: unknown): boolean {
  return (
    typeof value === 'object' &&
    value !== null &&
    !Array.isArray(value) &&
    (value as { masked?: unknown }).masked === true
  )
}

/** The values of a record with every masked value replaced by the placeholder. */
export function showMasks(values: Record<string, unknown>): Record<string, unknown> {
  let out: Record<string, unknown> | undefined
  for (const [id, value] of Object.entries(values)) {
    if (!isMasked(value)) continue
    out ??= { ...values }
    out[id] = MASKED_PLACEHOLDER
  }
  return out ?? values
}
