import { afterEach, describe, expect, it } from 'vitest'
import type { Messages } from './i18n'
import { ssoErrorMessage, takeSearchParams } from './ssoErrors'

describe('single sign-on errors', () => {
  afterEach(() => {
    window.history.replaceState(null, '', '/')
  })

  it('names every code the server sends, and falls back for others', () => {
    // Every message is its own name, so the test sees which one was chosen.
    const t = new Proxy({}, { get: (_, key) => String(key) }) as Messages
    expect(ssoErrorMessage('link_required', t)).toBe(t.ssoErrorLinkRequired)
    expect(ssoErrorMessage('unverified_email', t)).toBe(t.ssoErrorUnverifiedEmail)
    expect(ssoErrorMessage('something new', t)).toBe(t.ssoErrorFailed)
  })

  it('takes the parameters out of the address so a reload does not repeat them', () => {
    window.history.replaceState(null, '', '/?account=identities&linked=GitHub&view=1#top')
    expect(takeSearchParams(['account', 'linked', 'error'])).toEqual({
      account: 'identities',
      linked: 'GitHub',
    })
    expect(window.location.pathname + window.location.search + window.location.hash).toBe(
      '/?view=1#top',
    )
  })
})
