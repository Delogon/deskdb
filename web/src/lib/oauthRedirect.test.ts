import { beforeEach, describe, expect, it } from 'vitest'
import {
  forgetOAuthRequest,
  hostCanLookAlike,
  pendingOAuthRequest,
  rememberOAuthRequest,
  safeRedirect,
  validRequestId,
} from './oauthRedirect'

describe('safeRedirect', () => {
  it('lets web and app addresses through', () => {
    expect(safeRedirect('https://claude.ai/api/mcp/auth_callback?code=a&state=b')).toBe(
      'https://claude.ai/api/mcp/auth_callback?code=a&state=b',
    )
    expect(safeRedirect('http://127.0.0.1:33418/callback?code=a')).toContain('127.0.0.1:33418')
    expect(safeRedirect('cursor://anysphere.cursor-retrieval/oauth?code=a')).not.toBeNull()
  })
  it('refuses scripts, documents and anything that is not an address', () => {
    for (const bad of [
      'javascript:alert(1)',
      'JavaScript:alert(1)',
      'data:text/html,hi',
      'vbscript:x',
      'file:///etc/passwd',
      'blob:https://a/b',
      '/relative/path',
      '',
    ]) {
      expect(safeRedirect(bad)).toBeNull()
    }
  })
})

describe('request memory', () => {
  beforeEach(() => sessionStorage.clear())
  it('keeps a request across the sign-in and forgets it', () => {
    expect(pendingOAuthRequest()).toBeUndefined()
    rememberOAuthRequest('req_abc-123')
    expect(pendingOAuthRequest()).toBe('req_abc-123')
    forgetOAuthRequest()
    expect(pendingOAuthRequest()).toBeUndefined()
  })
  it('only accepts ids that are safe in an address', () => {
    expect(validRequestId('abc_DEF-123')).toBe(true)
    for (const bad of ['', 'a b', 'a/b', '../x', 'a?b=c', 'x'.repeat(101), undefined, 5]) {
      expect(validRequestId(bad)).toBe(false)
    }
  })
})

describe('hostCanLookAlike', () => {
  it('flags non-ASCII and encoded labels, not plain hosts', () => {
    expect(hostCanLookAlike('claude.ai')).toBe(false)
    expect(hostCanLookAlike('localhost:3000')).toBe(false)
    expect(hostCanLookAlike('clаude.ai')).toBe(true) // Cyrillic a
    expect(hostCanLookAlike('xn--clude-9ve.ai')).toBe(true)
    expect(hostCanLookAlike('claude.ai​')).toBe(true) // zero-width space
  })
})
