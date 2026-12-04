import { describe, expect, it } from 'vitest'
import { ApiError, needsReauthentication, needsTwoFactor } from './api/errors'
import {
  creationOptions,
  credentialJson,
  fromBase64url,
  passkeyCancelled,
  requestOptions,
  toBase64url,
} from './webauthn'

const bytes = (buffer: BufferSource | undefined) =>
  Array.from(
    buffer instanceof ArrayBuffer ? new Uint8Array(buffer) : new Uint8Array(buffer as Uint8Array),
  )

describe('webauthn conversion', () => {
  it('round-trips base64url without padding', () => {
    const data = new Uint8Array([251, 255, 0, 1, 62, 63])
    const text = toBase64url(data)
    expect(text).toBe('-_8AAT4_')
    expect(bytes(fromBase64url(text))).toEqual(Array.from(data))
    expect(bytes(fromBase64url('AQ'))).toEqual([1])
  })

  it('turns the server options into binary values', () => {
    const request = requestOptions({
      challenge: 'AQID',
      rpId: 'localhost',
      allowCredentials: [{ type: 'public-key', id: 'BAU', transports: ['usb'] }],
    })
    expect(bytes(request.challenge)).toEqual([1, 2, 3])
    expect(request.rpId).toBe('localhost')
    expect(bytes(request.allowCredentials?.[0]?.id)).toEqual([4, 5])

    const creation = creationOptions({
      challenge: 'AQID',
      rp: { id: 'localhost', name: 'DeskDB' },
      user: { id: 'Bwg', name: 'ada@example.org', displayName: 'Ada' },
      pubKeyCredParams: [{ type: 'public-key', alg: -7 }],
    })
    expect(bytes(creation.user.id)).toEqual([7, 8])
    expect(creation.user.name).toBe('ada@example.org')
    expect(creation.excludeCredentials).toBeUndefined()
  })

  it('writes an assertion in the JSON form the server reads', () => {
    const credential = {
      id: 'abc',
      rawId: new Uint8Array([1, 2]).buffer,
      type: 'public-key',
      authenticatorAttachment: 'platform',
      getClientExtensionResults: () => ({}),
      response: {
        clientDataJSON: new Uint8Array([3]).buffer,
        authenticatorData: new Uint8Array([4]).buffer,
        signature: new Uint8Array([5]).buffer,
        userHandle: null,
      },
    } as unknown as PublicKeyCredential
    expect(credentialJson(credential)).toEqual({
      id: 'abc',
      rawId: 'AQI',
      type: 'public-key',
      authenticatorAttachment: 'platform',
      clientExtensionResults: {},
      response: {
        clientDataJSON: 'Aw',
        authenticatorData: 'BA',
        signature: 'BQ',
        userHandle: undefined,
      },
    })
  })

  it('treats a dismissed dialog as no error', () => {
    expect(passkeyCancelled(new DOMException('no', 'NotAllowedError'))).toBe(true)
    expect(passkeyCancelled(new DOMException('no', 'SecurityError'))).toBe(false)
    expect(passkeyCancelled(new Error('no'))).toBe(false)
  })
})

describe('refusals the app acts on', () => {
  it('recognises the problem types', () => {
    const reauth = new ApiError(
      403,
      'Confirm',
      [],
      '',
      'urn:deskdb:problem:reauthentication-required',
    )
    const twoFactor = new ApiError(403, 'Set up', [], '', 'urn:deskdb:problem:two-factor-required')
    expect(needsReauthentication(reauth)).toBe(true)
    expect(needsReauthentication(twoFactor)).toBe(false)
    expect(needsTwoFactor(twoFactor)).toBe(true)
    expect(needsReauthentication(new ApiError(403, 'No'))).toBe(false)
  })
})
