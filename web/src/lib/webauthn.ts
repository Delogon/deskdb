// Passkeys in the browser. The server sends WebAuthn options in their JSON
// form, with binary values as base64url text, and expects the credential back
// in the same form (PublicKeyCredential.toJSON()). Browsers that cannot
// convert by themselves get the same conversion done here.

type JsonObject = Record<string, unknown>

/** Whether this browser can use passkeys at all. */
export function passkeysSupported(): boolean {
  return typeof window !== 'undefined' && typeof window.PublicKeyCredential === 'function'
}

export function fromBase64url(text: string): ArrayBuffer {
  const base64 = text.replace(/-/g, '+').replace(/_/g, '/')
  const padded = base64 + '='.repeat((4 - (base64.length % 4)) % 4)
  const binary = atob(padded)
  const bytes = new Uint8Array(binary.length)
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i)
  return bytes.buffer
}

export function toBase64url(buffer: ArrayBuffer | ArrayBufferView): string {
  const bytes =
    buffer instanceof ArrayBuffer
      ? new Uint8Array(buffer)
      : new Uint8Array(buffer.buffer, buffer.byteOffset, buffer.byteLength)
  let binary = ''
  for (const b of bytes) binary += String.fromCharCode(b)
  return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

function descriptors(list: unknown): PublicKeyCredentialDescriptor[] | undefined {
  if (!Array.isArray(list)) return undefined
  return list.map((d: JsonObject) => ({
    ...(d as object),
    type: 'public-key',
    id: fromBase64url(String(d.id)),
  })) as PublicKeyCredentialDescriptor[]
}

/** Turns the server's creation options into what navigator.credentials.create() takes. */
export function creationOptions(json: JsonObject): PublicKeyCredentialCreationOptions {
  const user = json.user as JsonObject
  return {
    ...(json as object),
    challenge: fromBase64url(String(json.challenge)),
    user: { ...(user as object), id: fromBase64url(String(user.id)) },
    excludeCredentials: descriptors(json.excludeCredentials),
  } as PublicKeyCredentialCreationOptions
}

/** Turns the server's request options into what navigator.credentials.get() takes. */
export function requestOptions(json: JsonObject): PublicKeyCredentialRequestOptions {
  return {
    ...(json as object),
    challenge: fromBase64url(String(json.challenge)),
    allowCredentials: descriptors(json.allowCredentials),
  } as PublicKeyCredentialRequestOptions
}

/** The JSON form of a credential, as the server reads it. */
export function credentialJson(credential: PublicKeyCredential): JsonObject {
  const response = credential.response
  const out: JsonObject = {
    id: credential.id,
    rawId: toBase64url(credential.rawId),
    type: credential.type,
    authenticatorAttachment: credential.authenticatorAttachment ?? undefined,
    clientExtensionResults: credential.getClientExtensionResults(),
  }
  if ('attestationObject' in response) {
    const attestation = response as AuthenticatorAttestationResponse
    out.response = {
      clientDataJSON: toBase64url(attestation.clientDataJSON),
      attestationObject: toBase64url(attestation.attestationObject),
      transports: attestation.getTransports?.() ?? [],
    }
  } else {
    const assertion = response as AuthenticatorAssertionResponse
    out.response = {
      clientDataJSON: toBase64url(assertion.clientDataJSON),
      authenticatorData: toBase64url(assertion.authenticatorData),
      signature: toBase64url(assertion.signature),
      userHandle: assertion.userHandle ? toBase64url(assertion.userHandle) : undefined,
    }
  }
  return out
}

/** Creates a passkey with the server's options and returns it in JSON form. */
export async function createPasskey(publicKey: JsonObject): Promise<JsonObject> {
  const credential = (await navigator.credentials.create({
    publicKey: creationOptions(publicKey),
  })) as PublicKeyCredential | null
  if (!credential) throw new Error('No passkey was created.')
  return credentialJson(credential)
}

/** Asks for a passkey with the server's options and returns the answer in JSON form. */
export async function getPasskey(publicKey: JsonObject): Promise<JsonObject> {
  const credential = (await navigator.credentials.get({
    publicKey: requestOptions(publicKey),
  })) as PublicKeyCredential | null
  if (!credential) throw new Error('No passkey was chosen.')
  return credentialJson(credential)
}

/** Whether the person dismissed the browser's passkey dialog, which is no error to show. */
export function passkeyCancelled(error: unknown): boolean {
  return (
    error instanceof DOMException &&
    (error.name === 'NotAllowedError' || error.name === 'AbortError')
  )
}
