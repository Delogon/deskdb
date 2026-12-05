// M5-S03: the first-run setup ends with the recovery kit step. The account is
// created, and the session opened, before the kit is confirmed; this flag keeps
// the router on /setup until the admin has typed the check code.
import { useSyncExternalStore } from 'react'

let pending = false
const listeners = new Set<() => void>()

export function setSetupKitPending(value: boolean) {
  if (pending === value) return
  pending = value
  for (const listener of listeners) listener()
}

export function useSetupKitPending(): boolean {
  return useSyncExternalStore(
    (listener) => {
      listeners.add(listener)
      return () => listeners.delete(listener)
    },
    () => pending,
    () => false,
  )
}
