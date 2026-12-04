import { useEffect, useRef, useState } from 'react'
import type { Messages } from './i18n'

/** The message for an error code the server put in the URL after single sign-on. */
export function ssoErrorMessage(code: string, t: Messages): string {
  switch (code) {
    case 'invalid_state':
      return t.ssoErrorInvalidState
    case 'provider_error':
      return t.ssoErrorProvider
    case 'provider_unavailable':
      return t.ssoErrorUnavailable
    case 'unverified_email':
      return t.ssoErrorUnverifiedEmail
    case 'link_required':
      return t.ssoErrorLinkRequired
    case 'registration_closed':
      return t.ssoErrorRegistrationClosed
    case 'identity_in_use':
      return t.ssoErrorIdentityInUse
    case 'account_disabled':
      return t.ssoErrorDisabled
    case 'rate_limited':
      return t.ssoErrorRateLimited
    case 'invitation_invalid':
      return t.ssoErrorInvitationInvalid
    default:
      return t.ssoErrorFailed
  }
}

/** Reads and removes the given parameters from the address bar, so a reload does not show them again. */
export function takeSearchParams(names: readonly string[]): Record<string, string> {
  const url = new URL(window.location.href)
  const out: Record<string, string> = {}
  for (const name of names) {
    const value = url.searchParams.get(name)
    if (value !== null) {
      out[name] = value
      url.searchParams.delete(name)
    }
  }
  if (Object.keys(out).length > 0) {
    window.history.replaceState(window.history.state, '', url.pathname + url.search + url.hash)
  }
  return out
}

/** Reads the given parameters from the address bar without changing it. */
export function readSearchParams(names: readonly string[]): Record<string, string> {
  const params = new URL(window.location.href).searchParams
  const out: Record<string, string> = {}
  for (const name of names) {
    const value = params.get(name)
    if (value !== null) out[name] = value
  }
  return out
}

/**
 * Reads the given parameters once, on the first render, and removes them from
 * the address bar after the component has mounted. Removing them during
 * render lost them whenever React discarded that first render and rendered
 * again: the second render found an address without them.
 */
export function useTakenSearchParams(names: readonly string[]): Record<string, string> {
  const [params] = useState(() => readSearchParams(names))
  const namesRef = useRef(names)
  useEffect(() => {
    takeSearchParams(namesRef.current)
  }, [])
  return params
}
