// Saving a file from the page: one way to do it, for text made in the page and for
// answers of the server alike.
import { type Answer, unwrap } from './api/errors'

/** Saves a blob as a file with this name, as a download in the browser. */
export function saveBlob(blob: Blob, name: string) {
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = name
  document.body.appendChild(link)
  link.click()
  link.remove()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

/** Saves text made in the page as a file. */
export function saveText(text: string, name: string, type: string) {
  saveBlob(new Blob([text], { type }), name)
}

/** The file name a Content-Disposition header gives, or the fallback. */
export function filenameFrom(disposition: string | null | undefined, fallback: string): string {
  const header = disposition ?? ''
  const encoded = /filename\*=UTF-8''([^;]+)/i.exec(header)?.[1]
  if (encoded) {
    try {
      return decodeURIComponent(encoded)
    } catch {
      // Not valid percent-encoding: use the plain name.
    }
  }
  return /filename="?([^";]+)"?/i.exec(header)?.[1] || fallback
}

/**
 * Waits for a request that answers with a file and saves it under the name the
 * server gave. The request is made with the SDK and `parseAs: 'blob'`, so a
 * refusal goes through the same handling as any other request: the end of a
 * session, the read-only state, the words of the server.
 */
export async function saveAnswer(answer: PromiseLike<Answer<unknown>>, fallbackName: string) {
  const settled = await answer
  const blob = (await unwrap(Promise.resolve(settled))) as Blob
  saveBlob(blob, filenameFrom(settled.response?.headers.get('Content-Disposition'), fallbackName))
}
