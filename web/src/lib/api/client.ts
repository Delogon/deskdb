// The one instance of the generated client, set up for this app.

import { parseJson, stringifyJson } from './exact'
import { jsonBodySerializer } from './generated/client'
import { client } from './generated/client.gen'

client.setConfig({
  // The API is on the same origin as the page.
  baseUrl: '',
  credentials: 'same-origin',
  // Answers are inspected where they are used, see errors.ts.
  throwOnError: false,
  ...jsonBodySerializer,
  bodySerializer: stringifyJson,
})

// Every JSON answer is read with the parser that keeps the digits of a number
// a JavaScript float cannot hold. The client then reads the rewritten body,
// in which such a number is text marked with a NUL, see exact.ts.
client.interceptors.response.use(async (response) => {
  if (!response.ok || !response.headers.get('Content-Type')?.includes('json')) {
    return response
  }
  const body = JSON.stringify(parseJson(await response.text()))
  const headers = new Headers(response.headers)
  headers.delete('Content-Length')
  headers.delete('Content-Encoding')
  return new Response(body, {
    status: response.status,
    statusText: response.statusText,
    headers,
  })
})
