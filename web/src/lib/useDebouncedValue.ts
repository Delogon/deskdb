import { useEffect, useState } from 'react'

/**
 * The value as it was once changes to it paused for delayMs. Typing produces
 * a value per key; this produces one per burst, which is what a request
 * should follow.
 */
export function useDebouncedValue<T>(value: T, delayMs: number): T {
  const [settled, setSettled] = useState(value)
  useEffect(() => {
    const timer = setTimeout(() => setSettled(value), delayMs)
    return () => clearTimeout(timer)
  }, [value, delayMs])
  return settled
}
