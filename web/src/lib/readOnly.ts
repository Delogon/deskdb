// Read-only mode (M5-S08): the server answers every change with a 503 problem
// of this type while its disk is almost full. The app notes it here, so that
// a banner above every page can say why nothing is saved.
import { useSyncExternalStore } from 'react'

/** The problem type of a refused change in read-only mode. */
export const READ_ONLY_PROBLEM = 'urn:deskdb:problem:read-only'

/** How long the banner stays without another refusal: the mode may have ended by then. */
const STALE_AFTER_MS = 2 * 60_000

let readOnly = false
let timer: ReturnType<typeof setTimeout> | undefined
const listeners = new Set<() => void>()

function set(value: boolean) {
  clearTimeout(timer)
  if (value) timer = setTimeout(() => set(false), STALE_AFTER_MS)
  if (readOnly === value) return
  readOnly = value
  for (const listener of listeners) listener()
}

/** A change was refused because the instance is read-only. */
export function noteReadOnly() {
  set(true)
}

/** A change went through, so the instance accepts changes. */
export function noteWritable() {
  if (readOnly) set(false)
}

/** Whether the last change was refused because of read-only mode. */
export function useReadOnly(): boolean {
  return useSyncExternalStore(
    (listener) => {
      listeners.add(listener)
      return () => listeners.delete(listener)
    },
    () => readOnly,
  )
}
