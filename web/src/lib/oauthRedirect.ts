// M6-A14: where the browser may go after an OAuth decision, and the person's
// place in the sign-in redirect.

const RETURN_KEY = 'deskdb_oauth_request'
const REQUEST_ID = /^[A-Za-z0-9_-]{1,100}$/

/** Whether a string can be an authorization request id (it travels in an address). */
export function validRequestId(id: unknown): id is string {
  return typeof id === 'string' && REQUEST_ID.test(id)
}

/**
 * The address the server gave back, if it is one a browser may be sent to: an
 * absolute address that is not a script, a document or a local file. The
 * server has validated it against the client's registered addresses; this is
 * the last check before the browser leaves.
 */
export function safeRedirect(value: string): string | null {
  let url: URL
  try {
    url = new URL(value)
  } catch {
    return null
  }
  const scheme = url.protocol.toLowerCase()
  if (['javascript:', 'data:', 'vbscript:', 'file:', 'blob:', 'about:'].includes(scheme))
    return null
  return url.href
}

/** Leaves the app for the address of the client. */
export function leaveFor(url: string) {
  window.location.assign(url)
}

/** Remembers the request of a person who must sign in first. */
export function rememberOAuthRequest(id: string) {
  try {
    sessionStorage.setItem(RETURN_KEY, id)
  } catch {
    // Without storage the person opens the link again after signing in.
  }
}

/** The request that waited for a sign-in, if any. */
export function pendingOAuthRequest(): string | undefined {
  try {
    const id = sessionStorage.getItem(RETURN_KEY)
    return validRequestId(id) ? id : undefined
  } catch {
    return undefined
  }
}

export function forgetOAuthRequest() {
  try {
    sessionStorage.removeItem(RETURN_KEY)
  } catch {
    // Nothing to forget.
  }
}

/**
 * Whether a host holds characters outside plain ASCII or an encoded
 * international label, which can look like other letters. The host is still
 * shown in full; this only adds a warning next to it.
 */
export function hostCanLookAlike(host: string): boolean {
  return (
    /[^\x21-\x7e]/.test(host) ||
    host
      .toLowerCase()
      .split('.')
      .some((l) => l.startsWith('xn--'))
  )
}

/**
 * The host that vouches for an app: for a client identified by a metadata
 * document, the host of the document's address, which DeskDB fetched. It is
 * the one fact about the app the server checked. A client that registered
 * itself has none.
 */
export function identifyingHost(client: {
  registration: string
  metadataUrl?: string | null
}): string | null {
  if (client.registration !== 'metadata' || !client.metadataUrl) return null
  try {
    return new URL(client.metadataUrl).host || null
  } catch {
    return null
  }
}

/**
 * The home page an app gave, if it can be shown: only when it is on the host
 * that vouches for the app, so that a copy cannot borrow a known address.
 */
export function vouchedHomePage(client: {
  registration: string
  metadataUrl?: string | null
  uri?: string | null
}): string | null {
  const host = identifyingHost(client)
  if (!host || !client.uri) return null
  try {
    return new URL(client.uri).host === host ? client.uri : null
  } catch {
    return null
  }
}
